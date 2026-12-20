#pragma once

#include <stddef.h>
#include <stdint.h>

#ifdef __cplusplus
extern "C" {
#endif

// Go callback trampolines (implemented in callbacks.go via //export)
extern void goQtSignalDispatch(uintptr_t id);
extern void goQtSignalRelease(uintptr_t id);
extern void goQtIdleDispatch(uintptr_t id);
extern void goQtFilesPicked(uintptr_t id, const char *joined);
extern void goQtDropFiles(uintptr_t id, const char *joined);
extern void goQtClipTextChanged(uintptr_t id, const char *text);

// Runtime version & thread marshaling
const char *sf_qt_version(void);
void sf_qt_idle_add(uintptr_t id);
void sf_qt_load_qss(const char *qss);
void sf_qt_set_color_scheme(int scheme); // 0=default, 1=light, 2=dark

// Application & Window
void *sf_qt_app_new(const char *app_id);
void sf_qt_app_on_activate(void *app, uintptr_t cb_id);
int sf_qt_app_run(void *app);
void sf_qt_app_quit(void *app);

void *sf_qt_window_new(const char *title, int width, int height);
void sf_qt_window_set_content(void *win, void *child);
void sf_qt_window_present(void *win);
void sf_qt_window_open_files_dialog(void *win, const char *title, uintptr_t cb_id);
void sf_qt_window_select_folder_dialog(void *win, const char *title, uintptr_t cb_id);

// Common widget operations
void sf_qt_widget_set_visible(void *w, int visible);
void sf_qt_widget_set_sensitive(void *w, int enabled);
void sf_qt_widget_set_hexpand(void *w, int expand);
void sf_qt_widget_set_vexpand(void *w, int expand);
void sf_qt_widget_set_halign(void *w, int align); // 0=fill, 1=start, 2=end, 3=center
void sf_qt_widget_set_valign(void *w, int align);
void sf_qt_widget_set_margins(void *w, int top, int bottom, int start, int end);
void sf_qt_widget_set_size_request(void *w, int width, int height);
void sf_qt_widget_add_class(void *w, const char *cls);
void sf_qt_widget_remove_class(void *w, const char *cls);
void sf_qt_widget_set_tooltip(void *w, const char *tip);
void sf_qt_widget_attach_file_drop(void *w, uintptr_t cb_id);

// ToastOverlay
void *sf_qt_toast_overlay_new(void *child);
void sf_qt_toast_overlay_show(void *overlay, const char *message);

// ToolbarView & HeaderBar
void *sf_qt_toolbar_view_new(void);
void sf_qt_toolbar_view_add_top_bar(void *tv, void *bar);
void sf_qt_toolbar_view_set_content(void *tv, void *content);

void *sf_qt_header_bar_new(void);
void sf_qt_header_bar_set_title_widget(void *hb, void *w);
void sf_qt_header_bar_pack_start(void *hb, void *w);
void sf_qt_header_bar_pack_end(void *hb, void *w);

// ViewStack & ViewSwitcher
void *sf_qt_view_stack_new(void);
void sf_qt_view_stack_add_page(void *stack, void *child, const char *name, const char *title, const char *icon_name);
void sf_qt_view_stack_set_visible_name(void *stack, const char *name);
void *sf_qt_view_switcher_new(void *stack);

// Banner
void *sf_qt_banner_new(const char *title);
void sf_qt_banner_set_title(void *banner, const char *title);
void sf_qt_banner_set_button_label(void *banner, const char *label);
void sf_qt_banner_set_revealed(void *banner, int revealed);
void sf_qt_banner_on_button_clicked(void *banner, uintptr_t cb_id);

// StatusPage
void *sf_qt_status_page_new(const char *icon_name, const char *title, const char *description);
void sf_qt_status_page_set_child(void *sp, void *child);

// Box, ScrolledWindow, Clamp, Separator
void *sf_qt_box_new(int vertical, int spacing);
void sf_qt_box_append(void *box, void *child);
void sf_qt_box_clear(void *box);

void *sf_qt_scroll_area_new(void *child);
void *sf_qt_clamp_new(int max_width, void *child);
void *sf_qt_separator_new(void);

// Label
void *sf_qt_label_new(const char *text);
void sf_qt_label_set_text(void *lbl, const char *text);
void sf_qt_label_set_wrap(void *lbl, int wrap);
void sf_qt_label_set_selectable(void *lbl, int selectable);
void sf_qt_label_set_xalign(void *lbl, float x);

// Button & ToggleButton
void *sf_qt_button_new(const char *label);
void *sf_qt_icon_button_new(const char *icon_name);
void sf_qt_button_set_label(void *btn, const char *label);
void sf_qt_button_on_clicked(void *btn, uintptr_t cb_id);

void *sf_qt_icon_toggle_button_new(const char *icon_name);
int sf_qt_toggle_button_get_active(void *btn);
void sf_qt_toggle_button_set_active(void *btn, int active);
void sf_qt_toggle_button_on_toggled(void *btn, uintptr_t cb_id);

// Entry
void *sf_qt_entry_new(const char *placeholder);
char *sf_qt_entry_get_text(void *ent);
void sf_qt_entry_set_text(void *ent, const char *text);
void sf_qt_entry_on_activate(void *ent, uintptr_t cb_id);

// ProgressBar & Image
void *sf_qt_progress_bar_new(void);
void sf_qt_progress_bar_set_fraction(void *pb, double frac);
void *sf_qt_image_from_file(const char *path, int pixel_size);
void *sf_qt_image_from_icon(const char *icon_name, int pixel_size);

// PreferencesPage, PreferencesGroup, ActionRow, SwitchRow, DropDown
void *sf_qt_prefs_page_new(void);
void sf_qt_prefs_page_add_group(void *page, void *grp);

void *sf_qt_prefs_group_new(const char *title, const char *description);
void sf_qt_prefs_group_add(void *grp, void *row);

void *sf_qt_action_row_new(const char *title, const char *subtitle);
void sf_qt_action_row_set_subtitle(void *row, const char *subtitle);
void sf_qt_action_row_add_suffix(void *row, void *suffix);

void *sf_qt_switch_row_new(const char *title, const char *subtitle);
int sf_qt_switch_row_get_active(void *row);
void sf_qt_switch_row_set_active(void *row, int active);
void sf_qt_switch_row_on_changed(void *row, uintptr_t cb_id);

void *sf_qt_dropdown_new(const char **options, int count);
int sf_qt_dropdown_get_selected(void *dd);
void sf_qt_dropdown_set_selected(void *dd, int idx);
void sf_qt_dropdown_on_changed(void *dd, uintptr_t cb_id);

// Clipboard
void sf_qt_clipboard_watch_text(uintptr_t cb_id);
void sf_qt_clipboard_set_text(const char *text);
void sf_qt_clipboard_set_png(const void *bytes, size_t len);

#ifdef __cplusplus
}
#endif
