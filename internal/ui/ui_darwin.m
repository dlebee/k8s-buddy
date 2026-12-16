// Native macOS shell: a transparent always-on-top character, a popover-like alert panel,
// an overview window and a menu bar item. All content is HTML served by the Go process.
// Compiled without ARC; globals hold +1 references for the app's lifetime.

#import <Cocoa/Cocoa.h>
#import <WebKit/WebKit.h>
#include "ui_darwin.h"
#include "_cgo_export.h"

// Must match the layout in web/character.html.
static const CGFloat kCharW = 280, kCharH = 200, kHitW = 120, kHitH = 140;
static const CGFloat kPanelW = 400, kPanelH = 580;

static NSString *gCharURL, *gPanelURL, *gOverviewURL;
static NSPanel *gCharWin, *gPanelWin;
static NSWindow *gOverviewWin;
static WKWebView *gOverviewView, *gCharView, *gPanelView;
static double gZoom = 1.0; // Settings → Appearance → Display size, for the overview and the panel
static NSView *gHitView;
// gCharScale is the floating buddy's size (1 = full). Only the character and its click area shrink;
// the speech bubble keeps its size so it stays readable.
static double gCharScale = 1;
static NSStatusItem *gStatus;
static NSMenu *gMenu;
static BOOL gDragging;
static BOOL gInspectable;
static NSTimeInterval gPanelAutoHiddenAt;
static int gAppSwitcher;
static BOOL gOverviewOpen; // open, minimized included
static BOOL gTrayHidden;   // macOS is hiding the menu bar icon (behind the notch, or switched off)

static void togglePanel(void);
static void applyAppSwitcher(void);
static void showOverview(NSString *tab);
static void setCharacterVisible(BOOL visible, BOOL notify);

static CGFloat hitW(void) { return kHitW * gCharScale; }
static CGFloat hitH(void) { return kHitH * gCharScale; }
// The window keeps the bubble's room on the left and its height; only the character's part narrows.
static CGFloat charW(void) { return kCharW - kHitW + hitW(); }

static NSRect hitRectOnScreen(void) {
    NSRect f = gCharWin.frame;
    return NSMakeRect(NSMaxX(f) - hitW(), f.origin.y, hitW(), hitH());
}

@interface BuddyPanel : NSPanel
@end
@implementation BuddyPanel
- (BOOL)canBecomeKeyWindow { return YES; }
@end

// Sits over the character and turns mouse input into drag / click / context menu.
@interface HitView : NSView
@end
@implementation HitView
- (BOOL)acceptsFirstMouse:(NSEvent *)e { return YES; }
- (void)mouseDown:(NSEvent *)event {
    NSWindow *w = self.window;
    NSPoint start = [NSEvent mouseLocation];
    NSPoint origin = w.frame.origin;
    // Whether the alert panel was open when this click began (the click itself may already have
    // hidden it, as the panel lost focus).
    BOOL panelOpen = gPanelWin.isVisible || [NSDate timeIntervalSinceReferenceDate] - gPanelAutoHiddenAt < 0.3;
    BOOL dragged = NO;
    gDragging = YES;
    while (YES) {
        NSEvent *e = [w nextEventMatchingMask:(NSEventMaskLeftMouseDragged | NSEventMaskLeftMouseUp)];
        NSPoint p = [NSEvent mouseLocation];
        CGFloat dx = p.x - start.x, dy = p.y - start.y;
        if (!dragged && (fabs(dx) > 3 || fabs(dy) > 3)) dragged = YES;
        if (dragged) {
            [w setFrameOrigin:NSMakePoint(origin.x + dx, origin.y + dy)];
            if (gPanelWin.isVisible) [gPanelWin orderOut:nil];
        }
        if (e.type == NSEventTypeLeftMouseUp) break;
    }
    gDragging = NO;
    if (dragged) {
        [w saveFrameUsingName:w.frameAutosaveName];
    } else if (panelOpen) {
        // A second click while the alert panel is open goes on to the full overview.
        showOverview(nil);
    } else {
        togglePanel();
    }
}
- (void)rightMouseDown:(NSEvent *)event {
    [NSMenu popUpContextMenu:gMenu withEvent:event forView:self];
}
@end

@interface BuddyController : NSObject <NSApplicationDelegate, NSMenuDelegate, NSWindowDelegate>
@end

@implementation BuddyController
- (void)applicationWillTerminate:(NSNotification *)n { goBuddyWillTerminate(); }
- (void)showAlerts:(id)sender { togglePanel(); }
- (void)showOverview:(id)sender { showOverview(nil); }
- (void)showSettings:(id)sender { showOverview(@"settings"); }
- (void)toggleCharacter:(id)sender { setCharacterVisible(!gCharWin.isVisible, YES); }
- (void)reloadOverview:(id)sender { [gOverviewView reload]; }
- (void)quit:(id)sender { [NSApp terminate:nil]; }
- (void)windowWillClose:(NSNotification *)n {
    if (n.object == gOverviewWin) {
        gOverviewOpen = NO;
        applyAppSwitcher();
    }
}
// Clicking the Dock icon (shown when Settings puts the app there) opens the overview.
- (BOOL)applicationShouldHandleReopen:(NSApplication *)app hasVisibleWindows:(BOOL)visible {
    showOverview(nil);
    return NO;
}
- (void)menuNeedsUpdate:(NSMenu *)menu {
    [[menu itemWithTag:10] setTitle:(gCharWin.isVisible ? @"Hide Buddy" : @"Show Buddy")];
}
- (void)windowDidResignKey:(NSNotification *)n {
    if (n.object == gPanelWin && gPanelWin.isVisible) {
        [gPanelWin orderOut:nil];
        gPanelAutoHiddenAt = [NSDate timeIntervalSinceReferenceDate];
    }
}
// Only let the character catch the mouse over the character itself, so the rest of its
// transparent window never blocks clicks meant for apps underneath.
- (void)trackMouse:(NSTimer *)t {
    if (!gCharWin.isVisible || gDragging) return;
    BOOL inside = NSPointInRect([NSEvent mouseLocation], hitRectOnScreen());
    if (gCharWin.ignoresMouseEvents == inside) gCharWin.ignoresMouseEvents = !inside;
}
@end

static BuddyController *gController;

// Keeps every web view on the app's own local server. The views have no address bar, so a page
// from anywhere else (a link that slipped into cluster data, a port-forwarded app) would look
// like part of k8s-buddy; such navigations are cancelled. Links meant for the browser go through
// the API (ingress-open, port-forward open), which opens them in the default browser.
@interface BuddyNavigation : NSObject <WKNavigationDelegate>
@end
@implementation BuddyNavigation
- (void)webView:(WKWebView *)wv decidePolicyForNavigationAction:(WKNavigationAction *)action
    decisionHandler:(void (^)(WKNavigationActionPolicy))decide {
    NSURL *u = action.request.URL;
    NSURL *home = [NSURL URLWithString:gOverviewURL];
    BOOL local = [u.scheme isEqualToString:@"http"] && home.host != nil && [u.host isEqualToString:home.host] &&
                 home.port != nil && [u.port isEqualToNumber:home.port];
    BOOL blank = [u.absoluteString isEqualToString:@"about:blank"];
    decide((local || blank) ? WKNavigationActionPolicyAllow : WKNavigationActionPolicyCancel);
}
@end

static BuddyNavigation *gNavigation; // web views hold their navigation delegate weakly

// BuddyWebView passes a trackpad pinch to the page. A web view embedded in an app doesn't give the
// page Safari's gesture events, so a pinch did nothing; here it calls window.buddyPinch(factor, x, y,
// phase) with the change since the last event and the fingers' position in page coordinates. Pages
// without that hook ignore the pinch, as before (the page itself never magnifies).
@interface BuddyWebView : WKWebView
@end
@implementation BuddyWebView
- (void)magnifyWithEvent:(NSEvent *)event {
    NSPoint p = [self convertPoint:event.locationInWindow fromView:nil];
    if (!self.isFlipped) p.y = self.bounds.size.height - p.y;
    // The page's coordinates are in CSS pixels, which pageZoom (Display size) scales.
    p.x /= self.pageZoom;
    p.y /= self.pageZoom;
    NSString *phase = (event.phase & NSEventPhaseBegan) ? @"start" : (event.phase & (NSEventPhaseEnded | NSEventPhaseCancelled)) ? @"end" : @"change";
    NSString *js = [NSString stringWithFormat:@"window.buddyPinch && window.buddyPinch(%f, %f, %f, '%@')",
                    1.0 + event.magnification, p.x, p.y, phase];
    [self evaluateJavaScript:js completionHandler:nil];
}
@end

static WKWebView *makeWebView(NSRect frame, NSString *url, BOOL transparent) {
    WKWebViewConfiguration *cfg = [[[WKWebViewConfiguration alloc] init] autorelease];
    // Pages here are zoomed by the web view (pageZoom, Display size), so they don't zoom
    // themselves with CSS as they do in a browser.
    WKUserScript *native = [[[WKUserScript alloc] initWithSource:@"window.buddyNative = true;"
                                                   injectionTime:WKUserScriptInjectionTimeAtDocumentStart
                                                forMainFrameOnly:YES] autorelease];
    [cfg.userContentController addUserScript:native];
    WKWebView *wv = [[BuddyWebView alloc] initWithFrame:frame configuration:cfg];
    if (!gNavigation) gNavigation = [[BuddyNavigation alloc] init];
    wv.navigationDelegate = gNavigation;
    wv.autoresizingMask = NSViewWidthSizable | NSViewHeightSizable;
    if (transparent) [wv setValue:@NO forKey:@"drawsBackground"];
    if (@available(macOS 13.3, *)) wv.inspectable = gInspectable;
    [wv loadRequest:[NSURLRequest requestWithURL:[NSURL URLWithString:url]]];
    return wv;
}

static NSPanel *makeFloatingPanel(NSRect frame) {
    NSPanel *p = [[BuddyPanel alloc] initWithContentRect:frame
                                               styleMask:(NSWindowStyleMaskBorderless | NSWindowStyleMaskNonactivatingPanel)
                                                 backing:NSBackingStoreBuffered
                                                   defer:NO];
    p.opaque = NO;
    p.backgroundColor = NSColor.clearColor;
    p.hasShadow = NO;
    p.level = NSFloatingWindowLevel;
    p.hidesOnDeactivate = NO;
    p.releasedWhenClosed = NO;
    p.collectionBehavior = NSWindowCollectionBehaviorCanJoinAllSpaces | NSWindowCollectionBehaviorFullScreenAuxiliary |
                           NSWindowCollectionBehaviorStationary | NSWindowCollectionBehaviorIgnoresCycle;
    return p;
}

static BOOL onSomeScreen(NSRect f) {
    NSPoint c = NSMakePoint(NSMidX(f), NSMidY(f));
    for (NSScreen *s in NSScreen.screens) {
        if (NSPointInRect(c, s.visibleFrame)) return YES;
    }
    return NO;
}

// applyCharSize resizes the buddy's window and click area to gCharScale, keeping its bottom-right
// corner (where the character stands) where it is, and the whole window on its screen.
static void applyCharSize(void) {
    if (!gCharWin) return;
    NSRect f = gCharWin.frame;
    NSRect n = NSMakeRect(NSMaxX(f) - charW(), f.origin.y, charW(), kCharH);
    NSRect vf = (gCharWin.screen ?: NSScreen.mainScreen).visibleFrame;
    n.origin.x = MAX(NSMinX(vf), MIN(n.origin.x, NSMaxX(vf) - n.size.width));
    n.origin.y = MAX(NSMinY(vf), MIN(n.origin.y, NSMaxY(vf) - n.size.height));
    [gCharWin setFrame:n display:YES];
    gHitView.frame = NSMakeRect(n.size.width - hitW(), 0, hitW(), hitH());
    [gCharView evaluateJavaScript:[NSString stringWithFormat:@"window.buddySetScale && window.buddySetScale(%f)", gCharScale] completionHandler:nil];
}

static void createCharacter(void) {
    NSRect vf = NSScreen.mainScreen.visibleFrame;
    NSRect frame = NSMakeRect(NSMaxX(vf) - kCharW - 16, vf.origin.y + 16, kCharW, kCharH);
    gCharWin = makeFloatingPanel(frame);
    gCharWin.ignoresMouseEvents = YES;
    NSView *content = gCharWin.contentView;
    gCharView = makeWebView(content.bounds, gCharURL, YES);
    WKUserScript *scale = [[[WKUserScript alloc] initWithSource:[NSString stringWithFormat:@"window.buddyScale = %f;", gCharScale]
                                                  injectionTime:WKUserScriptInjectionTimeAtDocumentStart
                                               forMainFrameOnly:YES] autorelease];
    [gCharView.configuration.userContentController addUserScript:scale];
    [content addSubview:gCharView];
    HitView *hit = [[HitView alloc] initWithFrame:NSMakeRect(kCharW - kHitW, 0, kHitW, kHitH)];
    hit.autoresizingMask = NSViewMinXMargin | NSViewMaxYMargin;
    [content addSubview:hit];
    gHitView = hit;
    [gCharWin setFrameAutosaveName:@"K8sBuddyCharacter"];
    if (!onSomeScreen(gCharWin.frame)) [gCharWin setFrame:frame display:NO];
    applyCharSize();
    NSTimer *t = [NSTimer timerWithTimeInterval:0.05 target:gController selector:@selector(trackMouse:) userInfo:nil repeats:YES];
    [[NSRunLoop mainRunLoop] addTimer:t forMode:NSRunLoopCommonModes];
}

static void createPanel(void) {
    gPanelWin = makeFloatingPanel(NSMakeRect(0, 0, kPanelW, kPanelH));
    gPanelWin.level = NSPopUpMenuWindowLevel;
    gPanelWin.delegate = gController;
    NSView *content = gPanelWin.contentView;
    gPanelView = makeWebView(content.bounds, gPanelURL, YES);
    gPanelView.pageZoom = gZoom;
    [content addSubview:gPanelView];
}

static void positionPanel(void) {
    NSRect anchor;
    NSScreen *screen;
    BOOL fromTray = !gCharWin.isVisible;
    if (fromTray) {
        anchor = gStatus.button.window.frame;
        screen = gStatus.button.window.screen ?: NSScreen.mainScreen;
    } else {
        anchor = hitRectOnScreen();
        screen = gCharWin.screen ?: NSScreen.mainScreen;
    }
    NSRect vf = screen.visibleFrame;
    // The page inside is zoomed by Display size: the panel grows or shrinks with it (never past
    // the screen), so its content isn't squeezed or cut off.
    CGFloat w = MIN(kPanelW * gZoom, vf.size.width), h = MIN(kPanelH * gZoom, vf.size.height);
    CGFloat x, y;
    if (fromTray) {
        x = NSMidX(anchor) - w / 2;
        y = NSMinY(anchor) - h;
    } else {
        x = NSMinX(anchor) - w + 14;
        if (x < NSMinX(vf)) x = NSMaxX(anchor) - 14;
        y = NSMinY(anchor);
    }
    x = MAX(NSMinX(vf), MIN(x, NSMaxX(vf) - w));
    y = MAX(NSMinY(vf), MIN(y, NSMaxY(vf) - h));
    [gPanelWin setFrame:NSMakeRect(x, y, w, h) display:NO];
}

static void togglePanel(void) {
    if (gPanelWin.isVisible) {
        [gPanelWin orderOut:nil];
        return;
    }
    if ([NSDate timeIntervalSinceReferenceDate] - gPanelAutoHiddenAt < 0.3) return;
    positionPanel();
    [gPanelWin makeKeyAndOrderFront:nil];
}

// Where the app shows (Settings → Alerts & buddy): 0 the menu bar only, 1 also in the Dock and
// Cmd-Tab while the overview is open, 2 always. Menu bar only is an accessory app: switching away
// from the overview leaves no way to Cmd-Tab back to it.

static void applyAppSwitcher(void) {
    // With the menu bar icon hidden there'd be no way to reach the app: show it in the Dock too.
    BOOL regular = gAppSwitcher == 2 || (gAppSwitcher == 1 && gOverviewOpen) || gTrayHidden;
    NSApplicationActivationPolicy want = regular ? NSApplicationActivationPolicyRegular : NSApplicationActivationPolicyAccessory;
    if (NSApp.activationPolicy != want) [NSApp setActivationPolicy:want];
}

// trayHidden says whether macOS is hiding the menu bar icon: switched off in System Settings →
// Menu Bar, or pushed behind the notch (or off the screen) when the menu bar is full. macOS
// doesn't tell the app either way.
static BOOL trayHidden(void) {
    NSWindow *w = gStatus.button.window;
    if (!gStatus.isVisible || w == nil || !w.isVisible) return YES;
    NSRect f = w.frame;
    NSScreen *screen = nil;
    for (NSScreen *s in NSScreen.screens) {
        if (NSIntersectsRect(f, s.frame)) { screen = s; break; }
    }
    if (screen == nil) return YES;
    // Behind the notch: between the two parts of the menu bar the notch leaves.
    NSRect left = screen.auxiliaryTopLeftArea, right = screen.auxiliaryTopRightArea;
    if (!NSIsEmptyRect(left) && !NSIsEmptyRect(right) && NSMidX(f) > NSMaxX(left) && NSMidX(f) < NSMinX(right)) return YES;
    return !(w.occlusionState & NSWindowOcclusionStateVisible);
}

// watchTray checks every few seconds whether the menu bar icon can be seen, and shows the app in
// the Dock while it can't (applyAppSwitcher; clicking the Dock icon opens the overview). While the
// menu bar itself is hidden (a full-screen app, or "Automatically hide and show the menu bar") the
// icon is hidden with it: that keeps the last answer, so the Dock icon doesn't come and go with it.
static void watchTray(void) {
    [NSTimer scheduledTimerWithTimeInterval:3 repeats:YES block:^(NSTimer *t) {
        if (![NSMenu menuBarVisible]) return;
        BOOL hidden = trayHidden();
        if (hidden != gTrayHidden) {
            gTrayHidden = hidden;
            applyAppSwitcher();
        }
    }];
}

static void showOverview(NSString *tab) {
    if (gPanelWin.isVisible) [gPanelWin orderOut:nil];
    if (!gOverviewWin) {
        NSRect frame = NSMakeRect(0, 0, 1280, 780);
        gOverviewWin = [[NSWindow alloc] initWithContentRect:frame
                                                   styleMask:(NSWindowStyleMaskTitled | NSWindowStyleMaskClosable |
                                                              NSWindowStyleMaskMiniaturizable | NSWindowStyleMaskResizable)
                                                     backing:NSBackingStoreBuffered
                                                       defer:NO];
        gOverviewWin.title = @"k8s-buddy";
        gOverviewWin.releasedWhenClosed = NO;
        gOverviewWin.delegate = gController;
        gOverviewWin.backgroundColor = [NSColor colorWithRed:0.043 green:0.055 blue:0.078 alpha:1];
        gOverviewWin.minSize = NSMakeSize(720, 420);
        [gOverviewWin center];
        [gOverviewWin setFrameAutosaveName:@"K8sBuddyOverview"];
        NSString *url = tab.length ? [NSString stringWithFormat:@"%@#%@", gOverviewURL, tab] : gOverviewURL;
        gOverviewView = makeWebView(gOverviewWin.contentView.bounds, url, NO);
        gOverviewView.pageZoom = gZoom;
        [gOverviewWin.contentView addSubview:gOverviewView];
    } else if (tab.length) {
        [gOverviewView evaluateJavaScript:[NSString stringWithFormat:@"window.buddyShowTab && buddyShowTab('%@')", tab]
                        completionHandler:nil];
    }
    gOverviewOpen = YES;
    applyAppSwitcher();
    [NSApp activateIgnoringOtherApps:YES];
    [gOverviewWin makeKeyAndOrderFront:nil];
}

static void setCharacterVisible(BOOL visible, BOOL notify) {
    if (visible == gCharWin.isVisible) return;
    if (visible) {
        [gCharWin orderFrontRegardless];
    } else {
        [gCharWin orderOut:nil];
        if (gPanelWin.isVisible) [gPanelWin orderOut:nil];
    }
    if (notify) goBuddyCharacterVisible(visible ? 1 : 0);
}

static NSMenuItem *addItem(NSMenu *m, NSString *title, SEL action, NSString *key) {
    NSMenuItem *it = [m addItemWithTitle:title action:action keyEquivalent:key];
    it.target = gController;
    return it;
}

static void createMenus(void) {
    gMenu = [[NSMenu alloc] initWithTitle:@"k8s-buddy"];
    gMenu.delegate = gController;
    addItem(gMenu, @"Alerts…", @selector(showAlerts:), @"");
    addItem(gMenu, @"Multi-cluster Overview", @selector(showOverview:), @"o");
    [gMenu addItem:[NSMenuItem separatorItem]];
    addItem(gMenu, @"Hide Buddy", @selector(toggleCharacter:), @"").tag = 10;
    addItem(gMenu, @"Settings…", @selector(showSettings:), @",");
    [gMenu addItem:[NSMenuItem separatorItem]];
    addItem(gMenu, @"Quit k8s-buddy", @selector(quit:), @"q");

    gStatus = [[[NSStatusBar systemStatusBar] statusItemWithLength:NSVariableStatusItemLength] retain];
    gStatus.button.title = @"⎈";
    gStatus.button.toolTip = @"k8s-buddy";
    gStatus.menu = gMenu;

    // Hidden main menu so standard shortcuts (copy/paste, close, quit) work in our windows.
    NSMenu *main = [[NSMenu alloc] init];
    NSMenuItem *appItem = [main addItemWithTitle:@"" action:nil keyEquivalent:@""];
    NSMenu *app = [[NSMenu alloc] init];
    [app addItemWithTitle:@"Quit k8s-buddy" action:@selector(terminate:) keyEquivalent:@"q"];
    appItem.submenu = app;
    NSMenuItem *editItem = [main addItemWithTitle:@"" action:nil keyEquivalent:@""];
    NSMenu *edit = [[NSMenu alloc] initWithTitle:@"Edit"];
    [edit addItemWithTitle:@"Undo" action:@selector(undo:) keyEquivalent:@"z"];
    [[edit addItemWithTitle:@"Redo" action:@selector(redo:) keyEquivalent:@"z"] setKeyEquivalentModifierMask:NSEventModifierFlagCommand | NSEventModifierFlagShift];
    [edit addItemWithTitle:@"Cut" action:@selector(cut:) keyEquivalent:@"x"];
    [edit addItemWithTitle:@"Copy" action:@selector(copy:) keyEquivalent:@"c"];
    [edit addItemWithTitle:@"Paste" action:@selector(paste:) keyEquivalent:@"v"];
    [edit addItemWithTitle:@"Select All" action:@selector(selectAll:) keyEquivalent:@"a"];
    editItem.submenu = edit;
    NSMenuItem *winItem = [main addItemWithTitle:@"" action:nil keyEquivalent:@""];
    NSMenu *win = [[NSMenu alloc] initWithTitle:@"Window"];
    [win addItemWithTitle:@"Close" action:@selector(performClose:) keyEquivalent:@"w"];
    [win addItemWithTitle:@"Minimize" action:@selector(performMiniaturize:) keyEquivalent:@"m"];
    addItem(win, @"Reload", @selector(reloadOverview:), @"r");
    winItem.submenu = win;
    NSApp.mainMenu = main;
}

void buddy_run(const char *characterURL, const char *panelURL, const char *overviewURL, int showCharacter, int inspectable, double characterScale) {
    gInspectable = inspectable != 0;
    gCharScale = characterScale; // the saved size: the window is created at it, before it shows
    @autoreleasepool {
        gCharURL = [[NSString alloc] initWithUTF8String:characterURL];
        gPanelURL = [[NSString alloc] initWithUTF8String:panelURL];
        gOverviewURL = [[NSString alloc] initWithUTF8String:overviewURL];

        [NSApplication sharedApplication];
        [NSApp setActivationPolicy:NSApplicationActivationPolicyAccessory];
        gController = [[BuddyController alloc] init];
        NSApp.delegate = gController;

        createMenus();
        watchTray();
        createCharacter();
        createPanel();
        if (showCharacter) [gCharWin orderFrontRegardless];
    }
    [NSApp run];
}

void buddy_set_tray(const char *title, const char *tooltip) {
    NSString *t = [[NSString alloc] initWithUTF8String:title];
    NSString *tt = [[NSString alloc] initWithUTF8String:tooltip];
    dispatch_async(dispatch_get_main_queue(), ^{
        gStatus.button.title = t;
        gStatus.button.toolTip = tt;
        [t release];
        [tt release];
    });
}

void buddy_show_overview(const char *tab) {
    NSString *t = [[NSString alloc] initWithUTF8String:tab];
    dispatch_async(dispatch_get_main_queue(), ^{
        showOverview(t);
        [t release];
    });
}

void buddy_toggle_panel(void) {
    dispatch_async(dispatch_get_main_queue(), ^{ togglePanel(); });
}

void buddy_hide_panel(void) {
    dispatch_async(dispatch_get_main_queue(), ^{ [gPanelWin orderOut:nil]; });
}

void buddy_set_character_visible(int visible) {
    dispatch_async(dispatch_get_main_queue(), ^{ setCharacterVisible(visible != 0, NO); });
}

void buddy_set_app_switcher(int mode) {
    dispatch_async(dispatch_get_main_queue(), ^{
        gAppSwitcher = mode;
        applyAppSwitcher();
    });
}

void buddy_set_zoom(double zoom) {
    dispatch_async(dispatch_get_main_queue(), ^{
        gZoom = zoom;
        if (gOverviewView) gOverviewView.pageZoom = zoom;
        if (gPanelView) gPanelView.pageZoom = zoom;
        if (gPanelWin.isVisible) positionPanel();
    });
}

void buddy_set_character_size(double scale) {
    dispatch_async(dispatch_get_main_queue(), ^{
        if (scale == gCharScale) return;
        gCharScale = scale;
        applyCharSize();
        if (gCharWin) [gCharWin saveFrameUsingName:gCharWin.frameAutosaveName];
    });
}

void buddy_quit(void) {
    dispatch_async(dispatch_get_main_queue(), ^{ [NSApp terminate:nil]; });
}
