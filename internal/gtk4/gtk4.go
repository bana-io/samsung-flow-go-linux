//go:build linux

package gtk4

/*
#cgo pkg-config: gtk4 libadwaita-1
#include <adwaita.h>
#include <gtk/gtk.h>
#include <stdint.h>
#include <stdlib.h>

extern void goGTKSignalDispatch(uintptr_t id);
extern void goGTKSignalRelease(uintptr_t id);
extern void goGTKIdleDispatch(uintptr_t id);
extern void goGTKFilesPicked(uintptr_t id, char *joined);
extern void goGTKDropFiles(uintptr_t id, char *joined);
extern void goGTKClipTextRead(uintptr_t id, char *text);

static void sf_signal_cb(gpointer instance, gpointer user_data) {
	(void)instance;
	goGTKSignalDispatch((uintptr_t)user_data);
}

static void sf_notify_cb(GObject *obj, GParamSpec *pspec, gpointer user_data) {
	(void)obj;
	(void)pspec;
	goGTKSignalDispatch((uintptr_t)user_data);
}

static void sf_destroy_cb(gpointer data, GClosure *closure) {
	(void)closure;
	goGTKSignalRelease((uintptr_t)data);
}

static void sf_connect(gpointer instance, const char *signal_name, uintptr_t id) {
	g_signal_connect_data(instance, signal_name, G_CALLBACK(sf_signal_cb), (gpointer)id, sf_destroy_cb, 0);
}

static void sf_connect_notify(gpointer instance, const char *detail, uintptr_t id) {
	g_signal_connect_data(instance, detail, G_CALLBACK(sf_notify_cb), (gpointer)id, sf_destroy_cb, 0);
}

static gboolean sf_idle_cb(gpointer user_data) {
	goGTKIdleDispatch((uintptr_t)user_data);
	return G_SOURCE_REMOVE;
}

static void sf_idle_add(uintptr_t id) {
	g_idle_add_full(G_PRIORITY_DEFAULT_IDLE, sf_idle_cb, (gpointer)id, NULL);
}

static void sf_load_css(const char *css_text) {
	GtkCssProvider *provider = gtk_css_provider_new();
	gtk_css_provider_load_from_string(provider, css_text);
	GdkDisplay *display = gdk_display_get_default();
	if (display != NULL) {
		gtk_style_context_add_provider_for_display(
			display,
			GTK_STYLE_PROVIDER(provider),
			GTK_STYLE_PROVIDER_PRIORITY_APPLICATION
		);
	}
	g_object_unref(provider);
}

static void sf_files_open_done(GObject *source, GAsyncResult *res, gpointer user_data) {
	GtkFileDialog *dlg = GTK_FILE_DIALOG(source);
	GError *err = NULL;
	GListModel *files = gtk_file_dialog_open_multiple_finish(dlg, res, &err);
	if (files == NULL) {
		if (err != NULL) g_error_free(err);
		goGTKFilesPicked((uintptr_t)user_data, NULL);
		return;
	}
	GString *joined = g_string_new("");
	guint n = g_list_model_get_n_items(files);
	for (guint i = 0; i < n; i++) {
		GFile *f = G_FILE(g_list_model_get_item(files, i));
		if (f != NULL) {
			char *p = g_file_get_path(f);
			if (p != NULL) {
				if (joined->len > 0) g_string_append_c(joined, '\n');
				g_string_append(joined, p);
				g_free(p);
			}
			g_object_unref(f);
		}
	}
	g_object_unref(files);
	char *str = g_string_free(joined, FALSE);
	goGTKFilesPicked((uintptr_t)user_data, str);
	g_free(str);
}

static void sf_open_files_dialog(GtkWindow *parent, const char *title, uintptr_t cb_id) {
	GtkFileDialog *dlg = gtk_file_dialog_new();
	gtk_file_dialog_set_title(dlg, title);
	gtk_file_dialog_open_multiple(dlg, parent, NULL, sf_files_open_done, (gpointer)cb_id);
	g_object_unref(dlg);
}

static void sf_folder_select_done(GObject *source, GAsyncResult *res, gpointer user_data) {
	GtkFileDialog *dlg = GTK_FILE_DIALOG(source);
	GError *err = NULL;
	GFile *folder = gtk_file_dialog_select_folder_finish(dlg, res, &err);
	if (folder == NULL) {
		if (err != NULL) g_error_free(err);
		goGTKFilesPicked((uintptr_t)user_data, NULL);
		return;
	}
	char *p = g_file_get_path(folder);
	g_object_unref(folder);
	goGTKFilesPicked((uintptr_t)user_data, p);
	if (p != NULL) g_free(p);
}

static void sf_select_folder_dialog(GtkWindow *parent, const char *title, uintptr_t cb_id) {
	GtkFileDialog *dlg = gtk_file_dialog_new();
	gtk_file_dialog_set_title(dlg, title);
	gtk_file_dialog_select_folder(dlg, parent, NULL, sf_folder_select_done, (gpointer)cb_id);
	g_object_unref(dlg);
}

static gboolean sf_on_drop_cb(GtkDropTarget *target, const GValue *value, double x, double y, gpointer user_data) {
	(void)target;
	(void)x;
	(void)y;
	if (!G_VALUE_HOLDS(value, GDK_TYPE_FILE_LIST)) {
		return FALSE;
	}
	GdkFileList *flist = g_value_get_boxed(value);
	if (flist == NULL) return FALSE;
	GSList *files = gdk_file_list_get_files(flist);
	GString *joined = g_string_new("");
	for (GSList *l = files; l != NULL; l = l->next) {
		GFile *f = G_FILE(l->data);
		char *p = g_file_get_path(f);
		if (p != NULL) {
			if (joined->len > 0) g_string_append_c(joined, '\n');
			g_string_append(joined, p);
			g_free(p);
		}
	}
	g_slist_free(files);
	char *str = g_string_free(joined, FALSE);
	goGTKDropFiles((uintptr_t)user_data, str);
	g_free(str);
	return TRUE;
}

static void sf_attach_file_drop_target(GtkWidget *widget, uintptr_t cb_id) {
	GtkDropTarget *dt = gtk_drop_target_new(GDK_TYPE_FILE_LIST, GDK_ACTION_COPY);
	g_signal_connect_data(dt, "drop", G_CALLBACK(sf_on_drop_cb), (gpointer)cb_id, sf_destroy_cb, 0);
	gtk_widget_add_controller(widget, GTK_EVENT_CONTROLLER(dt));
}

static void sf_clip_text_ready(GObject *source, GAsyncResult *res, gpointer user_data) {
	GdkClipboard *clip = GDK_CLIPBOARD(source);
	GError *err = NULL;
	char *txt = gdk_clipboard_read_text_finish(clip, res, &err);
	if (err != NULL) {
		g_error_free(err);
	}
	goGTKClipTextRead((uintptr_t)user_data, txt);
	if (txt != NULL) g_free(txt);
}

static void sf_watch_clipboard(uintptr_t changed_cb_id) {
	GdkDisplay *disp = gdk_display_get_default();
	if (disp == NULL) return;
	GdkClipboard *clip = gdk_display_get_clipboard(disp);
	if (clip == NULL) return;
	g_signal_connect_data(clip, "changed", G_CALLBACK(sf_signal_cb), (gpointer)changed_cb_id, sf_destroy_cb, 0);
}

static void sf_read_clipboard_text(uintptr_t read_cb_id) {
	GdkDisplay *disp = gdk_display_get_default();
	if (disp == NULL) return;
	GdkClipboard *clip = gdk_display_get_clipboard(disp);
	if (clip == NULL) return;
	gdk_clipboard_read_text_async(clip, NULL, sf_clip_text_ready, (gpointer)read_cb_id);
}

static void sf_set_clipboard_text(const char *text) {
	GdkDisplay *disp = gdk_display_get_default();
	if (disp == NULL) return;
	GdkClipboard *clip = gdk_display_get_clipboard(disp);
	if (clip == NULL) return;
	gdk_clipboard_set_text(clip, text);
}

static void sf_set_clipboard_png(const void *bytes, gsize len) {
	GdkDisplay *disp = gdk_display_get_default();
	if (disp == NULL) return;
	GdkClipboard *clip = gdk_display_get_clipboard(disp);
	if (clip == NULL) return;
	GBytes *gb = g_bytes_new(bytes, len);
	GError *err = NULL;
	GdkTexture *tex = gdk_texture_new_from_bytes(gb, &err);
	g_bytes_unref(gb);
	if (tex != NULL) {
		gdk_clipboard_set_texture(clip, tex);
		g_object_unref(tex);
	}
	if (err != NULL) g_error_free(err);
}

static void sf_remove_all_children(GtkBox *box) {
	GtkWidget *child = gtk_widget_get_first_child(GTK_WIDGET(box));
	while (child != NULL) {
		GtkWidget *next = gtk_widget_get_next_sibling(child);
		gtk_box_remove(box, child);
		child = next;
	}
}

static void sf_listbox_clear(GtkListBox *lb) {
	gtk_list_box_remove_all(lb);
}
*/
import "C"

import "unsafe"

// Orientation values.
type Orientation int

const (
	Horizontal Orientation = C.GTK_ORIENTATION_HORIZONTAL
	Vertical   Orientation = C.GTK_ORIENTATION_VERTICAL
)

// Align values.
type Align int

const (
	AlignFill   Align = C.GTK_ALIGN_FILL
	AlignStart  Align = C.GTK_ALIGN_START
	AlignEnd    Align = C.GTK_ALIGN_END
	AlignCenter Align = C.GTK_ALIGN_CENTER
)

// ColorScheme values matching AdwColorScheme.
type ColorScheme int

const (
	ColorSchemeDefault    ColorScheme = C.ADW_COLOR_SCHEME_DEFAULT
	ColorSchemeForceLight ColorScheme = C.ADW_COLOR_SCHEME_FORCE_LIGHT
	ColorSchemeForceDark  ColorScheme = C.ADW_COLOR_SCHEME_FORCE_DARK
)

// Widget wraps a *C.GtkWidget pointer and provides common GTK 4 widget layout/styling methods.
type Widget struct {
	ptr *C.GtkWidget
}

// IdleAdd schedules fn to execute on the GTK 4 main loop thread.
func IdleAdd(fn func()) {
	id := registerIdleCB(fn)
	C.sf_idle_add(C.uintptr_t(id))
}

// LoadCSS loads application-level CSS styling for the default GdkDisplay.
func LoadCSS(css string) {
	cStr := C.CString(css)
	defer C.free(unsafe.Pointer(cStr))
	C.sf_load_css(cStr)
}

// SetColorScheme updates Libadwaita's global light/dark color scheme.
func SetColorScheme(scheme ColorScheme) {
	mgr := C.adw_style_manager_get_default()
	if mgr != nil {
		C.adw_style_manager_set_color_scheme(mgr, C.AdwColorScheme(scheme))
	}
}

// Versions returns the linked runtime GTK 4 and Libadwaita version strings.
func Versions() (gtkVer string, adwVer string) {
	gtkVer = itoa3(int(C.gtk_get_major_version()), int(C.gtk_get_minor_version()), int(C.gtk_get_micro_version()))
	adwVer = itoa3(int(C.adw_get_major_version()), int(C.adw_get_minor_version()), int(C.adw_get_micro_version()))
	return gtkVer, adwVer
}

func itoa3(a, b, c int) string {
	return uitoa(a) + "." + uitoa(b) + "." + uitoa(c)
}

func uitoa(v int) string {
	if v == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for v > 0 {
		i--
		buf[i] = byte('0' + v%10)
		v /= 10
	}
	return string(buf[i:])
}

// App wraps *C.AdwApplication.
type App struct {
	ptr *C.AdwApplication
}

// NewApp creates a new Libadwaita GTK 4 application with NON_UNIQUE flags so multiple test/dev runs never collide unless desired.
func NewApp(appID string) *App {
	cID := C.CString(appID)
	defer C.free(unsafe.Pointer(cID))
	ptr := C.adw_application_new(cID, C.G_APPLICATION_DEFAULT_FLAGS)
	return &App{ptr: ptr}
}

// OnActivate registers the application startup/activate callback.
func (a *App) OnActivate(fn func()) {
	id := registerSignalCB(fn)
	cSig := C.CString("activate")
	defer C.free(unsafe.Pointer(cSig))
	C.sf_connect(C.gpointer(a.ptr), cSig, C.uintptr_t(id))
}

// Run starts the GApplication main loop and returns its exit status.
func (a *App) Run() int {
	return int(C.g_application_run((*C.GApplication)(unsafe.Pointer(a.ptr)), 0, nil))
}

// Quit exits the GApplication main loop.
func (a *App) Quit() {
	C.g_application_quit((*C.GApplication)(unsafe.Pointer(a.ptr)))
}

// Window wraps *C.AdwApplicationWindow.
type Window struct {
	Widget
}

// NewWindow creates an AdwApplicationWindow bound to app.
func NewWindow(app *App, title string, width, height int) *Window {
	w := C.adw_application_window_new((*C.GtkApplication)(unsafe.Pointer(app.ptr)))
	cTitle := C.CString(title)
	defer C.free(unsafe.Pointer(cTitle))
	C.gtk_window_set_title((*C.GtkWindow)(unsafe.Pointer(w)), cTitle)
	C.gtk_window_set_default_size((*C.GtkWindow)(unsafe.Pointer(w)), C.int(width), C.int(height))
	return &Window{Widget: Widget{ptr: w}}
}

func (w *Window) SetContent(child Widget) {
	C.adw_application_window_set_content((*C.AdwApplicationWindow)(unsafe.Pointer(w.ptr)), child.ptr)
}

func (w *Window) Present() {
	C.gtk_window_present((*C.GtkWindow)(unsafe.Pointer(w.ptr)))
}

func (w *Window) OpenFilesDialog(title string, onPicked func([]string)) {
	cTitle := C.CString(title)
	defer C.free(unsafe.Pointer(cTitle))
	id := registerFilePickCB(onPicked)
	C.sf_open_files_dialog((*C.GtkWindow)(unsafe.Pointer(w.ptr)), cTitle, C.uintptr_t(id))
}

func (w *Window) SelectFolderDialog(title string, onPicked func(string)) {
	cTitle := C.CString(title)
	defer C.free(unsafe.Pointer(cTitle))
	id := registerFilePickCB(func(paths []string) {
		if len(paths) > 0 && onPicked != nil {
			onPicked(paths[0])
		}
	})
	C.sf_select_folder_dialog((*C.GtkWindow)(unsafe.Pointer(w.ptr)), cTitle, C.uintptr_t(id))
}

// Widget common helpers
func (w Widget) SetVisible(v bool) {
	b := C.gboolean(C.FALSE)
	if v {
		b = C.TRUE
	}
	C.gtk_widget_set_visible(w.ptr, b)
}

func (w Widget) SetSensitive(v bool) {
	b := C.gboolean(C.FALSE)
	if v {
		b = C.TRUE
	}
	C.gtk_widget_set_sensitive(w.ptr, b)
}

func (w Widget) SetHExpand(v bool) {
	b := C.gboolean(C.FALSE)
	if v {
		b = C.TRUE
	}
	C.gtk_widget_set_hexpand(w.ptr, b)
}

func (w Widget) SetVExpand(v bool) {
	b := C.gboolean(C.FALSE)
	if v {
		b = C.TRUE
	}
	C.gtk_widget_set_vexpand(w.ptr, b)
}

func (w Widget) SetHAlign(a Align) {
	C.gtk_widget_set_halign(w.ptr, C.GtkAlign(a))
}

func (w Widget) SetVAlign(a Align) {
	C.gtk_widget_set_valign(w.ptr, C.GtkAlign(a))
}

func (w Widget) SetMargins(top, bottom, start, end int) {
	C.gtk_widget_set_margin_top(w.ptr, C.int(top))
	C.gtk_widget_set_margin_bottom(w.ptr, C.int(bottom))
	C.gtk_widget_set_margin_start(w.ptr, C.int(start))
	C.gtk_widget_set_margin_end(w.ptr, C.int(end))
}

func (w Widget) SetSizeRequest(width, height int) {
	C.gtk_widget_set_size_request(w.ptr, C.int(width), C.int(height))
}

func (w Widget) AddCSSClass(cls string) {
	cCls := C.CString(cls)
	defer C.free(unsafe.Pointer(cCls))
	C.gtk_widget_add_css_class(w.ptr, cCls)
}

func (w Widget) RemoveCSSClass(cls string) {
	cCls := C.CString(cls)
	defer C.free(unsafe.Pointer(cCls))
	C.gtk_widget_remove_css_class(w.ptr, cCls)
}

func (w Widget) SetTooltip(tip string) {
	cTip := C.CString(tip)
	defer C.free(unsafe.Pointer(cTip))
	C.gtk_widget_set_tooltip_text(w.ptr, cTip)
}

func (w Widget) AttachFileDropTarget(onDrop func([]string)) {
	id := registerDropCB(onDrop)
	C.sf_attach_file_drop_target(w.ptr, C.uintptr_t(id))
}

// ToastOverlay wraps *C.AdwToastOverlay.
type ToastOverlay struct {
	Widget
}

func NewToastOverlay(child Widget) *ToastOverlay {
	o := C.adw_toast_overlay_new()
	C.adw_toast_overlay_set_child((*C.AdwToastOverlay)(unsafe.Pointer(o)), child.ptr)
	return &ToastOverlay{Widget: Widget{ptr: o}}
}

func (o *ToastOverlay) ShowToast(message string) {
	cMsg := C.CString(message)
	defer C.free(unsafe.Pointer(cMsg))
	t := C.adw_toast_new(cMsg)
	C.adw_toast_set_timeout(t, 3)
	C.adw_toast_overlay_add_toast((*C.AdwToastOverlay)(unsafe.Pointer(o.ptr)), t)
}

// ToolbarView & HeaderBar
type ToolbarView struct {
	Widget
}

func NewToolbarView() *ToolbarView {
	return &ToolbarView{Widget: Widget{ptr: C.adw_toolbar_view_new()}}
}

func (tv *ToolbarView) AddTopBar(bar Widget) {
	C.adw_toolbar_view_add_top_bar((*C.AdwToolbarView)(unsafe.Pointer(tv.ptr)), bar.ptr)
}

func (tv *ToolbarView) SetContent(content Widget) {
	C.adw_toolbar_view_set_content((*C.AdwToolbarView)(unsafe.Pointer(tv.ptr)), content.ptr)
}

type HeaderBar struct {
	Widget
}

func NewHeaderBar() *HeaderBar {
	return &HeaderBar{Widget: Widget{ptr: C.adw_header_bar_new()}}
}

func (hb *HeaderBar) SetTitleWidget(w Widget) {
	C.adw_header_bar_set_title_widget((*C.AdwHeaderBar)(unsafe.Pointer(hb.ptr)), w.ptr)
}

func (hb *HeaderBar) PackStart(w Widget) {
	C.adw_header_bar_pack_start((*C.AdwHeaderBar)(unsafe.Pointer(hb.ptr)), w.ptr)
}

func (hb *HeaderBar) PackEnd(w Widget) {
	C.adw_header_bar_pack_end((*C.AdwHeaderBar)(unsafe.Pointer(hb.ptr)), w.ptr)
}

// ViewStack & ViewSwitcher
type ViewStack struct {
	Widget
}

func NewViewStack() *ViewStack {
	return &ViewStack{Widget: Widget{ptr: C.adw_view_stack_new()}}
}

func (vs *ViewStack) AddTitledWithIcon(child Widget, name, title, iconName string) {
	cName := C.CString(name)
	cTitle := C.CString(title)
	cIcon := C.CString(iconName)
	defer func() {
		C.free(unsafe.Pointer(cName))
		C.free(unsafe.Pointer(cTitle))
		C.free(unsafe.Pointer(cIcon))
	}()
	C.adw_view_stack_add_titled_with_icon((*C.AdwViewStack)(unsafe.Pointer(vs.ptr)), child.ptr, cName, cTitle, cIcon)
}

func (vs *ViewStack) SetVisibleChildName(name string) {
	cName := C.CString(name)
	defer C.free(unsafe.Pointer(cName))
	C.adw_view_stack_set_visible_child_name((*C.AdwViewStack)(unsafe.Pointer(vs.ptr)), cName)
}

func NewViewSwitcher(stack *ViewStack) Widget {
	sw := C.adw_view_switcher_new()
	C.adw_view_switcher_set_policy((*C.AdwViewSwitcher)(unsafe.Pointer(sw)), C.ADW_VIEW_SWITCHER_POLICY_WIDE)
	C.adw_view_switcher_set_stack((*C.AdwViewSwitcher)(unsafe.Pointer(sw)), (*C.AdwViewStack)(unsafe.Pointer(stack.ptr)))
	return Widget{ptr: sw}
}

// Banner wraps *C.AdwBanner.
type Banner struct {
	Widget
}

func NewBanner(title string) *Banner {
	cTitle := C.CString(title)
	defer C.free(unsafe.Pointer(cTitle))
	b := C.adw_banner_new(cTitle)
	return &Banner{Widget: Widget{ptr: b}}
}

func (b *Banner) SetTitle(title string) {
	cTitle := C.CString(title)
	defer C.free(unsafe.Pointer(cTitle))
	C.adw_banner_set_title((*C.AdwBanner)(unsafe.Pointer(b.ptr)), cTitle)
}

func (b *Banner) SetButtonLabel(label string) {
	cLbl := C.CString(label)
	defer C.free(unsafe.Pointer(cLbl))
	C.adw_banner_set_button_label((*C.AdwBanner)(unsafe.Pointer(b.ptr)), cLbl)
}

func (b *Banner) SetRevealed(revealed bool) {
	gb := C.gboolean(C.FALSE)
	if revealed {
		gb = C.TRUE
	}
	C.adw_banner_set_revealed((*C.AdwBanner)(unsafe.Pointer(b.ptr)), gb)
}

func (b *Banner) OnButtonClicked(fn func()) {
	id := registerSignalCB(fn)
	cSig := C.CString("button-clicked")
	defer C.free(unsafe.Pointer(cSig))
	C.sf_connect(C.gpointer(b.ptr), cSig, C.uintptr_t(id))
}

// StatusPage wraps *C.AdwStatusPage.
type StatusPage struct {
	Widget
}

func NewStatusPage(iconName, title, description string) *StatusPage {
	sp := C.adw_status_page_new()
	cIcon := C.CString(iconName)
	cTitle := C.CString(title)
	cDesc := C.CString(description)
	defer func() {
		C.free(unsafe.Pointer(cIcon))
		C.free(unsafe.Pointer(cTitle))
		C.free(unsafe.Pointer(cDesc))
	}()
	C.adw_status_page_set_icon_name((*C.AdwStatusPage)(unsafe.Pointer(sp)), cIcon)
	C.adw_status_page_set_title((*C.AdwStatusPage)(unsafe.Pointer(sp)), cTitle)
	C.adw_status_page_set_description((*C.AdwStatusPage)(unsafe.Pointer(sp)), cDesc)
	return &StatusPage{Widget: Widget{ptr: sp}}
}

func (sp *StatusPage) SetChild(child Widget) {
	C.adw_status_page_set_child((*C.AdwStatusPage)(unsafe.Pointer(sp.ptr)), child.ptr)
}

// Box wraps *C.GtkBox.
type Box struct {
	Widget
}

func NewBox(orient Orientation, spacing int) *Box {
	return &Box{Widget: Widget{ptr: C.gtk_box_new(C.GtkOrientation(orient), C.int(spacing))}}
}

func (b *Box) Append(child Widget) {
	C.gtk_box_append((*C.GtkBox)(unsafe.Pointer(b.ptr)), child.ptr)
}

func (b *Box) Clear() {
	C.sf_remove_all_children((*C.GtkBox)(unsafe.Pointer(b.ptr)))
}

// ScrolledWindow & Clamp
type ScrolledWindow struct {
	Widget
}

func NewScrolledWindow(child Widget) *ScrolledWindow {
	sw := C.gtk_scrolled_window_new()
	C.gtk_scrolled_window_set_policy((*C.GtkScrolledWindow)(unsafe.Pointer(sw)), C.GTK_POLICY_NEVER, C.GTK_POLICY_AUTOMATIC)
	C.gtk_scrolled_window_set_child((*C.GtkScrolledWindow)(unsafe.Pointer(sw)), child.ptr)
	w := &ScrolledWindow{Widget: Widget{ptr: sw}}
	w.SetVExpand(true)
	w.SetHExpand(true)
	return w
}

func NewClamp(maxSize int, child Widget) Widget {
	cl := C.adw_clamp_new()
	C.adw_clamp_set_maximum_size((*C.AdwClamp)(unsafe.Pointer(cl)), C.int(maxSize))
	C.adw_clamp_set_child((*C.AdwClamp)(unsafe.Pointer(cl)), child.ptr)
	return Widget{ptr: cl}
}

func NewSeparator() Widget {
	return Widget{ptr: C.gtk_separator_new(C.GTK_ORIENTATION_HORIZONTAL)}
}

// Label wraps *C.GtkLabel.
type Label struct {
	Widget
}

func NewLabel(text string) *Label {
	cTxt := C.CString(text)
	defer C.free(unsafe.Pointer(cTxt))
	l := C.gtk_label_new(cTxt)
	return &Label{Widget: Widget{ptr: l}}
}

func (l *Label) SetText(text string) {
	cTxt := C.CString(text)
	defer C.free(unsafe.Pointer(cTxt))
	C.gtk_label_set_text((*C.GtkLabel)(unsafe.Pointer(l.ptr)), cTxt)
}

func (l *Label) SetWrap(wrap bool) {
	b := C.gboolean(C.FALSE)
	if wrap {
		b = C.TRUE
	}
	C.gtk_label_set_wrap((*C.GtkLabel)(unsafe.Pointer(l.ptr)), b)
	C.gtk_label_set_wrap_mode((*C.GtkLabel)(unsafe.Pointer(l.ptr)), C.PANGO_WRAP_WORD_CHAR)
}

func (l *Label) SetSelectable(sel bool) {
	b := C.gboolean(C.FALSE)
	if sel {
		b = C.TRUE
	}
	C.gtk_label_set_selectable((*C.GtkLabel)(unsafe.Pointer(l.ptr)), b)
}

func (l *Label) SetXAlign(x float32) {
	C.gtk_label_set_xalign((*C.GtkLabel)(unsafe.Pointer(l.ptr)), C.float(x))
}

// Buttons
type Button struct {
	Widget
}

func NewButton(label string) *Button {
	cLbl := C.CString(label)
	defer C.free(unsafe.Pointer(cLbl))
	return &Button{Widget: Widget{ptr: C.gtk_button_new_with_label(cLbl)}}
}

func NewIconButton(iconName string) *Button {
	cIcon := C.CString(iconName)
	defer C.free(unsafe.Pointer(cIcon))
	return &Button{Widget: Widget{ptr: C.gtk_button_new_from_icon_name(cIcon)}}
}

func (b *Button) SetLabel(label string) {
	cLbl := C.CString(label)
	defer C.free(unsafe.Pointer(cLbl))
	C.gtk_button_set_label((*C.GtkButton)(unsafe.Pointer(b.ptr)), cLbl)
}

func (b *Button) OnClicked(fn func()) {
	id := registerSignalCB(fn)
	cSig := C.CString("clicked")
	defer C.free(unsafe.Pointer(cSig))
	C.sf_connect(C.gpointer(b.ptr), cSig, C.uintptr_t(id))
}

type ToggleButton struct {
	Widget
}

func NewIconToggleButton(iconName string) *ToggleButton {
	b := C.gtk_toggle_button_new()
	cIcon := C.CString(iconName)
	defer C.free(unsafe.Pointer(cIcon))
	C.gtk_button_set_icon_name((*C.GtkButton)(unsafe.Pointer(b)), cIcon)
	return &ToggleButton{Widget: Widget{ptr: b}}
}

func (tb *ToggleButton) Active() bool {
	return C.gtk_toggle_button_get_active((*C.GtkToggleButton)(unsafe.Pointer(tb.ptr))) != C.FALSE
}

func (tb *ToggleButton) SetActive(active bool) {
	gb := C.gboolean(C.FALSE)
	if active {
		gb = C.TRUE
	}
	C.gtk_toggle_button_set_active((*C.GtkToggleButton)(unsafe.Pointer(tb.ptr)), gb)
}

func (tb *ToggleButton) OnToggled(fn func()) {
	id := registerSignalCB(fn)
	cSig := C.CString("toggled")
	defer C.free(unsafe.Pointer(cSig))
	C.sf_connect(C.gpointer(tb.ptr), cSig, C.uintptr_t(id))
}

// Entry wraps *C.GtkEntry.
type Entry struct {
	Widget
}

func NewEntry(placeholder string) *Entry {
	e := C.gtk_entry_new()
	cPh := C.CString(placeholder)
	defer C.free(unsafe.Pointer(cPh))
	C.gtk_entry_set_placeholder_text((*C.GtkEntry)(unsafe.Pointer(e)), cPh)
	return &Entry{Widget: Widget{ptr: e}}
}

func (e *Entry) Text() string {
	buf := C.gtk_entry_get_buffer((*C.GtkEntry)(unsafe.Pointer(e.ptr)))
	return C.GoString(C.gtk_entry_buffer_get_text(buf))
}

func (e *Entry) SetText(text string) {
	cTxt := C.CString(text)
	defer C.free(unsafe.Pointer(cTxt))
	buf := C.gtk_entry_get_buffer((*C.GtkEntry)(unsafe.Pointer(e.ptr)))
	C.gtk_entry_buffer_set_text(buf, cTxt, C.int(len(text)))
}

func (e *Entry) OnActivate(fn func()) {
	id := registerSignalCB(fn)
	cSig := C.CString("activate")
	defer C.free(unsafe.Pointer(cSig))
	C.sf_connect(C.gpointer(e.ptr), cSig, C.uintptr_t(id))
}

// ProgressBar & Spinner & Image
type ProgressBar struct {
	Widget
}

func NewProgressBar() *ProgressBar {
	return &ProgressBar{Widget: Widget{ptr: C.gtk_progress_bar_new()}}
}

func (pb *ProgressBar) SetFraction(f float64) {
	C.gtk_progress_bar_set_fraction((*C.GtkProgressBar)(unsafe.Pointer(pb.ptr)), C.double(f))
}

func NewImageFromFile(path string, pixelSize int) Widget {
	cPath := C.CString(path)
	defer C.free(unsafe.Pointer(cPath))
	img := C.gtk_image_new_from_file(cPath)
	C.gtk_image_set_pixel_size((*C.GtkImage)(unsafe.Pointer(img)), C.int(pixelSize))
	return Widget{ptr: img}
}

func NewImageFromIcon(iconName string, pixelSize int) Widget {
	cIcon := C.CString(iconName)
	defer C.free(unsafe.Pointer(cIcon))
	img := C.gtk_image_new_from_icon_name(cIcon)
	C.gtk_image_set_pixel_size((*C.GtkImage)(unsafe.Pointer(img)), C.int(pixelSize))
	return Widget{ptr: img}
}

// ListBox wraps *C.GtkListBox.
type ListBox struct {
	Widget
}

func NewListBox() *ListBox {
	lb := C.gtk_list_box_new()
	C.gtk_list_box_set_selection_mode((*C.GtkListBox)(unsafe.Pointer(lb)), C.GTK_SELECTION_NONE)
	return &ListBox{Widget: Widget{ptr: lb}}
}

func (lb *ListBox) Append(row Widget) {
	C.gtk_list_box_append((*C.GtkListBox)(unsafe.Pointer(lb.ptr)), row.ptr)
}

func (lb *ListBox) Clear() {
	C.sf_listbox_clear((*C.GtkListBox)(unsafe.Pointer(lb.ptr)))
}

// Libadwaita Preferences Widgets
type PreferencesPage struct {
	Widget
}

func NewPreferencesPage() *PreferencesPage {
	return &PreferencesPage{Widget: Widget{ptr: C.adw_preferences_page_new()}}
}

func (pp *PreferencesPage) AddGroup(grp *PreferencesGroup) {
	C.adw_preferences_page_add((*C.AdwPreferencesPage)(unsafe.Pointer(pp.ptr)), (*C.AdwPreferencesGroup)(unsafe.Pointer(grp.ptr)))
}

type PreferencesGroup struct {
	Widget
}

func NewPreferencesGroup(title, description string) *PreferencesGroup {
	g := C.adw_preferences_group_new()
	cTitle := C.CString(title)
	cDesc := C.CString(description)
	defer func() {
		C.free(unsafe.Pointer(cTitle))
		C.free(unsafe.Pointer(cDesc))
	}()
	C.adw_preferences_group_set_title((*C.AdwPreferencesGroup)(unsafe.Pointer(g)), cTitle)
	if description != "" {
		C.adw_preferences_group_set_description((*C.AdwPreferencesGroup)(unsafe.Pointer(g)), cDesc)
	}
	return &PreferencesGroup{Widget: Widget{ptr: g}}
}

func (pg *PreferencesGroup) Add(row Widget) {
	C.adw_preferences_group_add((*C.AdwPreferencesGroup)(unsafe.Pointer(pg.ptr)), row.ptr)
}

type ActionRow struct {
	Widget
}

func NewActionRow(title, subtitle string) *ActionRow {
	r := C.adw_action_row_new()
	cTitle := C.CString(title)
	cSub := C.CString(subtitle)
	defer func() {
		C.free(unsafe.Pointer(cTitle))
		C.free(unsafe.Pointer(cSub))
	}()
	C.adw_preferences_row_set_title((*C.AdwPreferencesRow)(unsafe.Pointer(r)), cTitle)
	C.adw_action_row_set_subtitle((*C.AdwActionRow)(unsafe.Pointer(r)), cSub)
	return &ActionRow{Widget: Widget{ptr: r}}
}

func (ar *ActionRow) SetSubtitle(subtitle string) {
	cSub := C.CString(subtitle)
	defer C.free(unsafe.Pointer(cSub))
	C.adw_action_row_set_subtitle((*C.AdwActionRow)(unsafe.Pointer(ar.ptr)), cSub)
}

func (ar *ActionRow) AddSuffix(w Widget) {
	C.adw_action_row_add_suffix((*C.AdwActionRow)(unsafe.Pointer(ar.ptr)), w.ptr)
}

type SwitchRow struct {
	Widget
}

func NewSwitchRow(title, subtitle string) *SwitchRow {
	r := C.adw_switch_row_new()
	cTitle := C.CString(title)
	cSub := C.CString(subtitle)
	defer func() {
		C.free(unsafe.Pointer(cTitle))
		C.free(unsafe.Pointer(cSub))
	}()
	C.adw_preferences_row_set_title((*C.AdwPreferencesRow)(unsafe.Pointer(r)), cTitle)
	C.adw_action_row_set_subtitle((*C.AdwActionRow)(unsafe.Pointer(r)), cSub)
	return &SwitchRow{Widget: Widget{ptr: r}}
}

func (sr *SwitchRow) Active() bool {
	return C.adw_switch_row_get_active((*C.AdwSwitchRow)(unsafe.Pointer(sr.ptr))) != C.FALSE
}

func (sr *SwitchRow) SetActive(active bool) {
	gb := C.gboolean(C.FALSE)
	if active {
		gb = C.TRUE
	}
	C.adw_switch_row_set_active((*C.AdwSwitchRow)(unsafe.Pointer(sr.ptr)), gb)
}

func (sr *SwitchRow) OnChanged(fn func()) {
	id := registerSignalCB(fn)
	cDetail := C.CString("notify::active")
	defer C.free(unsafe.Pointer(cDetail))
	C.sf_connect_notify(C.gpointer(sr.ptr), cDetail, C.uintptr_t(id))
}

type DropDown struct {
	Widget
}

func NewDropDown(options []string) *DropDown {
	cArr := make([]*C.char, len(options)+1)
	for i, s := range options {
		cArr[i] = C.CString(s)
	}
	cArr[len(options)] = nil
	defer func() {
		for i := 0; i < len(options); i++ {
			C.free(unsafe.Pointer(cArr[i]))
		}
	}()
	dd := C.gtk_drop_down_new_from_strings((**C.char)(unsafe.Pointer(&cArr[0])))
	return &DropDown{Widget: Widget{ptr: dd}}
}

func (dd *DropDown) Selected() int {
	return int(C.gtk_drop_down_get_selected((*C.GtkDropDown)(unsafe.Pointer(dd.ptr))))
}

func (dd *DropDown) SetSelected(idx int) {
	C.gtk_drop_down_set_selected((*C.GtkDropDown)(unsafe.Pointer(dd.ptr)), C.guint(idx))
}

func (dd *DropDown) OnChanged(fn func()) {
	id := registerSignalCB(fn)
	cDetail := C.CString("notify::selected")
	defer C.free(unsafe.Pointer(cDetail))
	C.sf_connect_notify(C.gpointer(dd.ptr), cDetail, C.uintptr_t(id))
}

// GdkClipboard helpers
func WatchClipboardText(onText func(string)) {
	id := registerSignalCB(func() {
		rid := registerClipTextCB(onText)
		C.sf_read_clipboard_text(C.uintptr_t(rid))
	})
	C.sf_watch_clipboard(C.uintptr_t(id))
}

func SetClipboardText(text string) {
	cTxt := C.CString(text)
	defer C.free(unsafe.Pointer(cTxt))
	C.sf_set_clipboard_text(cTxt)
}

func SetClipboardPNG(pngBytes []byte) {
	if len(pngBytes) == 0 {
		return
	}
	C.sf_set_clipboard_png(unsafe.Pointer(&pngBytes[0]), C.gsize(len(pngBytes)))
}
