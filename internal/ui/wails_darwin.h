#ifndef K8S_BUDDY_WAILS_DARWIN_H
#define K8S_BUDDY_WAILS_DARWIN_H

typedef struct { int x, y, w, h; } buddyRect; // from the top left of the main screen, in points

enum { buddyMouseDown, buddyMouseDrag, buddyMouseDropped, buddyMouseClick };
enum { buddyMenuAlerts = 1, buddyMenuOverview, buddyMenuToggle, buddyMenuSettings, buddyMenuQuit };

const char *buddy_prepare(void);
const char *buddy_attach(void *window, int inspectable);
void buddy_menus(void);
void buddy_set_tray(const char *title, const char *tooltip);
buddyRect buddy_tray_place(void);
void buddy_set_app_switcher(int mode);
void buddy_is_overview(void *window);
void buddy_overview_open(int open);
buddyRect buddy_work_area(int x, int y);
void buddy_pointer(int *x, int *y, int *held);

void buddy_view_script(void *window, const char *js);
void buddy_view_load(void *window, const char *url);
void buddy_view_reload(void *window);
void buddy_view_eval(void *window, const char *js);
void buddy_view_zoom(void *window, double zoom);
int buddy_view_visible(void *window);
int buddy_view_focused(void *window);
void buddy_view_hide(void *window);
void buddy_view_show(void *window);
void buddy_view_present(void *window);
void buddy_view_floating(void *window, int panel);
void buddy_view_mouse(void *window, buddyRect hit);
buddyRect buddy_view_bounds(void *window);
void buddy_view_set_bounds(void *window, buddyRect r);
void buddy_view_set_min(void *window, int w, int h);
int buddy_view_restore(void *window, const char *name);
void buddy_view_autosave(void *window, const char *name);

#endif
