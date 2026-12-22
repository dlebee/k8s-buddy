// What the Mac windows need that Wails has no option for: rules for where a page may go, a buddy
// that takes the mouse only where it is drawn, the menu bar item and the Dock icon. Wails owns the
// app, the windows and their web views. Compiled without ARC; globals hold +1 references for the
// app's lifetime. Everything here runs on the main thread.

#import <Cocoa/Cocoa.h>
#import <WebKit/WebKit.h>
#import <objc/runtime.h>
#include "wails_darwin.h"
#include "_cgo_export.h"

static NSStatusItem *gStatus;
static NSMenu *gMenu;
static NSWindow *gCharWin, *gOverviewWin;
static NSView *gHitView;
static BOOL gDragging;
static int gAppSwitcher;
static BOOL gOverviewOpen; // open, minimized included
static BOOL gTrayHidden;   // macOS is hiding the menu bar icon (behind the notch, or switched off)

// --- places on screen: Go counts from the top left, AppKit from the bottom left -------------------

static CGFloat screenTop(void) { return NSMaxY(NSScreen.screens.firstObject.frame); }

static buddyRect fromCocoa(NSRect r) {
    return (buddyRect){(int)lround(r.origin.x), (int)lround(screenTop() - NSMaxY(r)), (int)lround(r.size.width), (int)lround(r.size.height)};
}

static NSRect toCocoa(buddyRect r) { return NSMakeRect(r.x, screenTop() - r.y - r.h, r.w, r.h); }

// The part of the screen at x, y that the menu bar and the Dock leave free; the nearest screen's
// when no screen is there (it was unplugged).
buddyRect buddy_work_area(int x, int y) {
    NSPoint p = NSMakePoint(x + 0.5, screenTop() - y - 0.5);
    NSScreen *best = nil;
    CGFloat bestDist = 0;
    for (NSScreen *s in NSScreen.screens) {
        NSRect f = s.frame;
        CGFloat dx = MAX(MAX(NSMinX(f) - p.x, 0), p.x - NSMaxX(f)), dy = MAX(MAX(NSMinY(f) - p.y, 0), p.y - NSMaxY(f));
        CGFloat dist = dx * dx + dy * dy;
        if (best == nil || dist < bestDist) {
            best = s;
            bestDist = dist;
        }
    }
    return best ? fromCocoa(best.visibleFrame) : (buddyRect){0, 0, 1280, 780};
}

void buddy_pointer(int *x, int *y, int *held) {
    NSPoint p = NSEvent.mouseLocation;
    *x = (int)p.x;
    *y = (int)(screenTop() - p.y);
    *held = (NSEvent.pressedMouseButtons & 1) != 0;
}

// --- rules for the pages --------------------------------------------------------------------------
//
// Wails loads any address a page navigates to. The views have no address bar, so a page from
// anywhere else (a link that slipped into cluster data, a port-forwarded app) would look like part
// of k8s-buddy: these rules, put on Wails' own delegate before it makes a window, keep every web
// view on the app's local server. Links meant for the browser go through the API.

static void guardNavigation(id self, SEL _cmd, WKWebView *wv, WKNavigationAction *action, void (^decide)(WKNavigationActionPolicy)) {
    const char *u = action.request.URL.absoluteString.UTF8String;
    decide(u != NULL && goBuddyAllow((char *)u) ? WKNavigationActionPolicyAllow : WKNavigationActionPolicyCancel);
}

static WKWebView *guardNewWindow(id self, SEL _cmd, WKWebView *wv, WKWebViewConfiguration *cfg, WKNavigationAction *a, WKWindowFeatures *f) {
    return nil;
}

// Wails ignores the close button of a window it didn't show itself. The overview really closes (it
// is kept, and opens again); the buddy and the panel only hide from k8s-buddy's own menu.
static BOOL shouldClose(id self, SEL _cmd, NSWindow *w) { return w == gOverviewWin; }

// A web view embedded in an app doesn't give the page Safari's gesture events, so a trackpad pinch
// did nothing. This calls window.buddyPinch(factor, x, y, phase) with the change since the last
// event and the fingers' position in page coordinates. Pages without that hook ignore the pinch.
static void pinch(WKWebView *self, SEL _cmd, NSEvent *event) {
    NSPoint p = [self convertPoint:event.locationInWindow fromView:nil];
    if (!self.isFlipped) p.y = self.bounds.size.height - p.y;
    // The page's coordinates are in CSS pixels, which pageZoom (Display size) scales.
    p.x /= self.pageZoom;
    p.y /= self.pageZoom;
    NSString *phase = (event.phase & NSEventPhaseBegan) ? @"start" : (event.phase & (NSEventPhaseEnded | NSEventPhaseCancelled)) ? @"end" : @"change";
    [self evaluateJavaScript:[NSString stringWithFormat:@"window.buddyPinch && window.buddyPinch(%f, %f, %f, '%@')",
                              1.0 + event.magnification, p.x, p.y, phase] completionHandler:nil];
}

#define NAV_RULE @selector(webView:decidePolicyForNavigationAction:decisionHandler:)
#define NAV_RULE_LONG @selector(webView:decidePolicyForNavigationAction:preferences:decisionHandler:)
#define WINDOW_RULE @selector(webView:createWebViewWithConfiguration:forNavigationAction:windowFeatures:)

// buddy_prepare puts the rules on Wails' window class. It returns what is wrong when a later Wails
// is no longer what they were written for: it must be looked at before any page is shown.
const char *buddy_prepare(void) {
    static BOOL done = NO;
    if (done) return NULL;
    Class wails = objc_getClass("WebviewWindowDelegate");
    if (!wails) return "Wails' window class is missing";
    if (class_getInstanceMethod(wails, NAV_RULE) || class_getInstanceMethod(wails, NAV_RULE_LONG) || class_getInstanceMethod(wails, WINDOW_RULE))
        return "Wails now has navigation rules of its own";
    Method close = class_getInstanceMethod(wails, @selector(windowShouldClose:));
    Method magnify = class_getInstanceMethod([WKWebView class], @selector(magnifyWithEvent:));
    if (!close || !magnify) return "Wails' windows or web views changed";
    if (!class_addMethod(wails, NAV_RULE, (IMP)guardNavigation, "v@:@@@?") || !class_addMethod(wails, WINDOW_RULE, (IMP)guardNewWindow, "@@:@@@@"))
        return "the navigation rules couldn't be added";
    method_setImplementation(close, (IMP)shouldClose);
    // Adds the method when WKWebView only inherits it, so no other kind of view is changed.
    if (!class_addMethod([WKWebView class], @selector(magnifyWithEvent:), (IMP)pinch, method_getTypeEncoding(magnify)))
        method_setImplementation(magnify, (IMP)pinch);
    done = YES;
    return NULL;
}

static WKWebView *webOf(void *window) { return [(id)window webView]; }

// buddy_attach checks that a window Wails just made follows the rules: a delegate having some
// method there is not enough, it must be ours.
const char *buddy_attach(void *window, int inspectable) {
    NSWindow *w = (NSWindow *)window;
    if (![w respondsToSelector:@selector(webView)] || ![webOf(window) isKindOfClass:[WKWebView class]]) return "its web view isn't where Wails puts it";
    WKWebView *web = webOf(window);
    NSObject *nav = (NSObject *)web.navigationDelegate, *ui = (NSObject *)web.UIDelegate;
    if ([nav respondsToSelector:NAV_RULE_LONG] || ![nav respondsToSelector:NAV_RULE] || [nav methodForSelector:NAV_RULE] != (IMP)guardNavigation ||
        ![ui respondsToSelector:WINDOW_RULE] || [ui methodForSelector:WINDOW_RULE] != (IMP)guardNewWindow)
        return "it doesn't follow the navigation rules";
    if (@available(macOS 13.3, *)) web.inspectable = inspectable != 0;
    web.frame = web.superview.bounds; // Wails makes it a point larger than the window
    w.releasedWhenClosed = NO;
    return NULL;
}

// --- one window -----------------------------------------------------------------------------------

void buddy_view_script(void *window, const char *js) {
    WKUserScript *s = [[[WKUserScript alloc] initWithSource:@(js) injectionTime:WKUserScriptInjectionTimeAtDocumentStart forMainFrameOnly:YES] autorelease];
    [webOf(window).configuration.userContentController addUserScript:s];
}

void buddy_view_load(void *window, const char *url) { [webOf(window) loadRequest:[NSURLRequest requestWithURL:[NSURL URLWithString:@(url)]]]; }
void buddy_view_reload(void *window) { [webOf(window) reload]; }
void buddy_view_eval(void *window, const char *js) { [webOf(window) evaluateJavaScript:@(js) completionHandler:nil]; }
void buddy_view_zoom(void *window, double zoom) { webOf(window).pageZoom = zoom; }
int buddy_view_visible(void *window) { return ((NSWindow *)window).isVisible; }
int buddy_view_focused(void *window) { return ((NSWindow *)window).isKeyWindow; }

void buddy_view_hide(void *window) {
    // Closing (not just hiding) the overview also leaves full screen.
    if (window == gOverviewWin) [gOverviewWin close];
    else [(NSWindow *)window orderOut:nil];
}

// Shows the window without taking the focus from the app in use.
void buddy_view_show(void *window) { [(NSWindow *)window orderFrontRegardless]; }

// Shows the window in front, with the focus. The alert panel takes it without making k8s-buddy the
// active app.
void buddy_view_present(void *window) {
    if (![(NSWindow *)window isKindOfClass:[NSPanel class]]) [NSApp activateIgnoringOtherApps:YES];
    [(NSWindow *)window makeKeyAndOrderFront:nil];
}

void buddy_view_floating(void *window, int panel) {
    NSPanel *p = (NSPanel *)window;
    p.styleMask = NSWindowStyleMaskBorderless | NSWindowStyleMaskNonactivatingPanel;
    p.opaque = NO;
    p.backgroundColor = NSColor.clearColor;
    p.hasShadow = NO;
    p.movableByWindowBackground = NO;
    p.level = panel ? NSPopUpMenuWindowLevel : NSFloatingWindowLevel;
    p.collectionBehavior = NSWindowCollectionBehaviorCanJoinAllSpaces | NSWindowCollectionBehaviorFullScreenAuxiliary |
                           NSWindowCollectionBehaviorStationary | NSWindowCollectionBehaviorIgnoresCycle;
    [webOf(window) setValue:@NO forKey:@"drawsBackground"];
}

buddyRect buddy_view_bounds(void *window) { return fromCocoa(((NSWindow *)window).frame); }
void buddy_view_set_bounds(void *window, buddyRect r) { [(NSWindow *)window setFrame:toCocoa(r) display:YES]; }
void buddy_view_set_min(void *window, int w, int h) { ((NSWindow *)window).minSize = NSMakeSize(w, h); }

// Puts the window where macOS last saved it under name; 0 when it didn't.
int buddy_view_restore(void *window, const char *name) { return [(NSWindow *)window setFrameUsingName:@(name)]; }
void buddy_view_autosave(void *window, const char *name) { [(NSWindow *)window setFrameAutosaveName:@(name)]; }

// --- the mouse over the buddy ---------------------------------------------------------------------

// Sits over the character and turns mouse input into drag / click / context menu.
@interface BuddyHitView : NSView
@end
@implementation BuddyHitView
- (BOOL)acceptsFirstMouse:(NSEvent *)e { return YES; }
- (void)mouseDown:(NSEvent *)event {
    NSWindow *w = self.window;
    NSPoint start = NSEvent.mouseLocation, origin = w.frame.origin;
    BOOL dragged = NO;
    goBuddyMouse(buddyMouseDown);
    gDragging = YES;
    while (YES) {
        NSEvent *e = [w nextEventMatchingMask:(NSEventMaskLeftMouseDragged | NSEventMaskLeftMouseUp)];
        NSPoint p = NSEvent.mouseLocation;
        CGFloat dx = p.x - start.x, dy = p.y - start.y;
        if (!dragged && (fabs(dx) > 3 || fabs(dy) > 3)) {
            dragged = YES;
            goBuddyMouse(buddyMouseDrag);
        }
        if (dragged) [w setFrameOrigin:NSMakePoint(origin.x + dx, origin.y + dy)];
        if (e.type == NSEventTypeLeftMouseUp) break;
    }
    gDragging = NO;
    goBuddyMouse(dragged ? buddyMouseDropped : buddyMouseClick);
}
- (void)rightMouseDown:(NSEvent *)event { [NSMenu popUpContextMenu:gMenu withEvent:event forView:self]; }
@end

// Lets the buddy's window catch the mouse only in hit (from the window's top left), so the rest of
// its transparent window never blocks clicks meant for apps underneath. macOS has no such setting
// for a part of a window, so the pointer is watched.
void buddy_view_mouse(void *window, buddyRect hit) {
    NSView *content = ((NSWindow *)window).contentView;
    NSRect r = NSMakeRect(hit.x, content.bounds.size.height - hit.y - hit.h, hit.w, hit.h);
    if (gHitView) {
        gHitView.frame = r;
        return;
    }
    gCharWin = (NSWindow *)window;
    gCharWin.ignoresMouseEvents = YES;
    gHitView = [[BuddyHitView alloc] initWithFrame:r];
    gHitView.autoresizingMask = NSViewMinXMargin | NSViewMaxYMargin;
    [content addSubview:gHitView];
    NSTimer *t = [NSTimer timerWithTimeInterval:0.05 repeats:YES block:^(NSTimer *timer) {
        if (!gCharWin.isVisible || gDragging) return;
        NSRect on = [gCharWin convertRectToScreen:gHitView.frame];
        BOOL inside = NSPointInRect(NSEvent.mouseLocation, on);
        if (gCharWin.ignoresMouseEvents == inside) gCharWin.ignoresMouseEvents = !inside;
    }];
    [NSRunLoop.mainRunLoop addTimer:t forMode:NSRunLoopCommonModes];
}

// --- the menu bar item, the shortcuts and the Dock icon -------------------------------------------

@interface BuddyMenuTarget : NSObject <NSMenuDelegate>
@end
@implementation BuddyMenuTarget
- (void)choose:(NSMenuItem *)item { goBuddyMenu((int)item.tag); }
- (void)reloadOverview:(id)sender { if (gOverviewWin) buddy_view_reload(gOverviewWin); }
- (void)menuNeedsUpdate:(NSMenu *)menu {
    NSMenuItem *it = [menu itemWithTag:buddyMenuToggle];
    it.title = gCharWin.isVisible ? @"Hide Buddy" : @"Show Buddy";
}
- (void)windowClosed:(NSNotification *)n {
    if (n.object == gOverviewWin) buddy_overview_open(0);
}
@end

static BuddyMenuTarget *gTarget;

// Where the app shows (Settings → Alerts & buddy): 0 the menu bar only, 1 also in the Dock and
// Cmd-Tab while the overview is open, 2 always. Menu bar only is an accessory app: switching away
// from the overview leaves no way to Cmd-Tab back to it.
static void applyAppSwitcher(void) {
    // With the menu bar icon hidden there'd be no way to reach the app: show it in the Dock too.
    BOOL regular = gAppSwitcher == 2 || (gAppSwitcher == 1 && gOverviewOpen) || gTrayHidden;
    NSApplicationActivationPolicy want = regular ? NSApplicationActivationPolicyRegular : NSApplicationActivationPolicyAccessory;
    if (NSApp.activationPolicy != want) [NSApp setActivationPolicy:want];
}

void buddy_set_app_switcher(int mode) {
    gAppSwitcher = mode;
    applyAppSwitcher();
}

void buddy_overview_open(int open) {
    gOverviewOpen = open != 0;
    applyAppSwitcher();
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
        if ([NSMenu menuBarVisible]) gTrayHidden = trayHidden();
        applyAppSwitcher(); // Wails sets its own choice once, some time after the start
    }];
}

static void addItem(NSString *title, NSString *key, int tag) {
    NSMenuItem *it = [gMenu addItemWithTitle:title action:@selector(choose:) keyEquivalent:key];
    it.target = gTarget;
    it.tag = tag;
}

static NSMenu *addMenu(NSMenu *bar, NSString *title) {
    NSMenu *m = [[[NSMenu alloc] initWithTitle:title] autorelease];
    [bar addItemWithTitle:title action:nil keyEquivalent:@""].submenu = m;
    return m;
}

void buddy_menus(void) {
    gTarget = [[BuddyMenuTarget alloc] init];
    gMenu = [[NSMenu alloc] initWithTitle:@"k8s-buddy"];
    gMenu.delegate = gTarget;
    addItem(@"Alerts…", @"", buddyMenuAlerts);
    addItem(@"Multi-cluster Overview", @"o", buddyMenuOverview);
    [gMenu addItem:[NSMenuItem separatorItem]];
    addItem(@"Hide Buddy", @"", buddyMenuToggle);
    addItem(@"Settings…", @",", buddyMenuSettings);
    [gMenu addItem:[NSMenuItem separatorItem]];
    addItem(@"Quit k8s-buddy", @"q", buddyMenuQuit);

    gStatus = [[[NSStatusBar systemStatusBar] statusItemWithLength:NSVariableStatusItemLength] retain];
    gStatus.button.title = @"⎈";
    gStatus.button.toolTip = @"k8s-buddy";
    gStatus.menu = gMenu;

    // The main menu, so standard shortcuts (copy/paste, close, quit) work in our windows.
    NSMenu *bar = [[[NSMenu alloc] init] autorelease];
    [addMenu(bar, @"") addItemWithTitle:@"Quit k8s-buddy" action:@selector(terminate:) keyEquivalent:@"q"];
    NSMenu *edit = addMenu(bar, @"Edit");
    [edit addItemWithTitle:@"Undo" action:@selector(undo:) keyEquivalent:@"z"];
    [edit addItemWithTitle:@"Redo" action:@selector(redo:) keyEquivalent:@"z"].keyEquivalentModifierMask = NSEventModifierFlagCommand | NSEventModifierFlagShift;
    [edit addItemWithTitle:@"Cut" action:@selector(cut:) keyEquivalent:@"x"];
    [edit addItemWithTitle:@"Copy" action:@selector(copy:) keyEquivalent:@"c"];
    [edit addItemWithTitle:@"Paste" action:@selector(paste:) keyEquivalent:@"v"];
    [edit addItemWithTitle:@"Select All" action:@selector(selectAll:) keyEquivalent:@"a"];
    NSMenu *win = addMenu(bar, @"Window");
    [win addItemWithTitle:@"Close" action:@selector(performClose:) keyEquivalent:@"w"];
    [win addItemWithTitle:@"Minimize" action:@selector(performMiniaturize:) keyEquivalent:@"m"];
    [win addItemWithTitle:@"Reload" action:@selector(reloadOverview:) keyEquivalent:@"r"].target = gTarget;
    NSApp.mainMenu = bar;

    [NSNotificationCenter.defaultCenter addObserver:gTarget selector:@selector(windowClosed:) name:NSWindowWillCloseNotification object:nil];
    watchTray();
}

void buddy_set_tray(const char *title, const char *tooltip) {
    gStatus.button.title = @(title);
    gStatus.button.toolTip = @(tooltip);
}

buddyRect buddy_tray_place(void) { return fromCocoa(gStatus.button.window.frame); }

void buddy_is_overview(void *window) { gOverviewWin = (NSWindow *)window; }
