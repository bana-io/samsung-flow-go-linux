//go:build linux

package qt6

/*
#cgo pkg-config: Qt6Widgets Qt6DBus
#cgo CXXFLAGS: -std=c++17 -fPIC
#include <stdlib.h>
#include "bridge.h"
*/
import "C"

import "unsafe"

// Orientation values.
type Orientation int

const (
	Horizontal Orientation = 0
	Vertical   Orientation = 1
)

// Align values.
type Align int

const (
	AlignFill   Align = 0
	AlignStart  Align = 1
	AlignEnd    Align = 2
	AlignCenter Align = 3
)

// ColorScheme values matching Qt::ColorScheme.
type ColorScheme int

const (
	ColorSchemeDefault    ColorScheme = 0
	ColorSchemeForceLight ColorScheme = 1
	ColorSchemeForceDark  ColorScheme = 2
)

// Widget wraps a native QWidget* handle.
type Widget struct {
	ptr unsafe.Pointer
}

// IdleAdd schedules fn to execute on the Qt 6 main GUI thread.
func IdleAdd(fn func()) {
	id := registerIdleCB(fn)
	C.sf_qt_idle_add(C.uintptr_t(id))
}

// LoadStyleSheet applies an application-wide Qt Style Sheet (QSS).
func LoadStyleSheet(qss string) {
	cStr := C.CString(qss)
	defer C.free(unsafe.Pointer(cStr))
	C.sf_qt_load_qss(cStr)
}

// SetColorScheme updates Qt's application color scheme (System / Light / Dark).
func SetColorScheme(scheme ColorScheme) {
	C.sf_qt_set_color_scheme(C.int(scheme))
}

// Version returns the linked runtime Qt 6 version string.
func Version() string {
	return C.GoString(C.sf_qt_version())
}

// App wraps QApplication.
type App struct {
	ptr unsafe.Pointer
}

// NewApp initializes a Qt 6 QApplication with the given desktop app ID.
func NewApp(appID string) *App {
	cID := C.CString(appID)
	defer C.free(unsafe.Pointer(cID))
	return &App{ptr: C.sf_qt_app_new(cID)}
}

// OnActivate registers the startup callback invoked once the Qt event loop begins.
func (a *App) OnActivate(fn func()) {
	id := registerSignalCB(fn)
	C.sf_qt_app_on_activate(a.ptr, C.uintptr_t(id))
}

// Run starts the Qt main event loop and returns its exit code.
func (a *App) Run() int {
	return int(C.sf_qt_app_run(a.ptr))
}

// Quit exits the Qt main event loop.
func (a *App) Quit() {
	C.sf_qt_app_quit(a.ptr)
}

// Window wraps QMainWindow.
type Window struct {
	Widget
}

// NewWindow creates a QMainWindow with title and initial size.
func NewWindow(_ *App, title string, width, height int) *Window {
	cTitle := C.CString(title)
	defer C.free(unsafe.Pointer(cTitle))
	return &Window{Widget: Widget{ptr: C.sf_qt_window_new(cTitle, C.int(width), C.int(height))}}
}

func (w *Window) SetContent(child Widget) {
	C.sf_qt_window_set_content(w.ptr, child.ptr)
}

func (w *Window) Present() {
	C.sf_qt_window_present(w.ptr)
}

func (w *Window) OpenFilesDialog(title string, onPicked func([]string)) {
	cTitle := C.CString(title)
	defer C.free(unsafe.Pointer(cTitle))
	id := registerFilePickCB(onPicked)
	C.sf_qt_window_open_files_dialog(w.ptr, cTitle, C.uintptr_t(id))
}

func (w *Window) SelectFolderDialog(title string, onPicked func(string)) {
	cTitle := C.CString(title)
	defer C.free(unsafe.Pointer(cTitle))
	id := registerFilePickCB(func(paths []string) {
		if len(paths) > 0 && onPicked != nil {
			onPicked(paths[0])
		}
	})
	C.sf_qt_window_select_folder_dialog(w.ptr, cTitle, C.uintptr_t(id))
}

// Widget common helpers
func (w Widget) SetVisible(v bool) {
	C.sf_qt_widget_set_visible(w.ptr, boolToCInt(v))
}

func (w Widget) SetSensitive(v bool) {
	C.sf_qt_widget_set_sensitive(w.ptr, boolToCInt(v))
}

func (w Widget) SetHExpand(v bool) {
	C.sf_qt_widget_set_hexpand(w.ptr, boolToCInt(v))
}

func (w Widget) SetVExpand(v bool) {
	C.sf_qt_widget_set_vexpand(w.ptr, boolToCInt(v))
}

func (w Widget) SetHAlign(a Align) {
	C.sf_qt_widget_set_halign(w.ptr, C.int(a))
}

func (w Widget) SetVAlign(a Align) {
	C.sf_qt_widget_set_valign(w.ptr, C.int(a))
}

func (w Widget) SetMargins(top, bottom, start, end int) {
	C.sf_qt_widget_set_margins(w.ptr, C.int(top), C.int(bottom), C.int(start), C.int(end))
}

func (w Widget) SetSizeRequest(width, height int) {
	C.sf_qt_widget_set_size_request(w.ptr, C.int(width), C.int(height))
}

func (w Widget) AddCSSClass(cls string) {
	cCls := C.CString(cls)
	defer C.free(unsafe.Pointer(cCls))
	C.sf_qt_widget_add_class(w.ptr, cCls)
}

func (w Widget) RemoveCSSClass(cls string) {
	cCls := C.CString(cls)
	defer C.free(unsafe.Pointer(cCls))
	C.sf_qt_widget_remove_class(w.ptr, cCls)
}

func (w Widget) SetTooltip(tip string) {
	cTip := C.CString(tip)
	defer C.free(unsafe.Pointer(cTip))
	C.sf_qt_widget_set_tooltip(w.ptr, cTip)
}

func (w Widget) AttachFileDropTarget(onDrop func([]string)) {
	id := registerDropCB(onDrop)
	C.sf_qt_widget_attach_file_drop(w.ptr, C.uintptr_t(id))
}

// ToastOverlay displays transient bottom-center toast pills over its child widget.
type ToastOverlay struct {
	Widget
}

func NewToastOverlay(child Widget) *ToastOverlay {
	return &ToastOverlay{Widget: Widget{ptr: C.sf_qt_toast_overlay_new(child.ptr)}}
}

func (o *ToastOverlay) ShowToast(message string) {
	cMsg := C.CString(message)
	defer C.free(unsafe.Pointer(cMsg))
	C.sf_qt_toast_overlay_show(o.ptr, cMsg)
}

// ToolbarView & HeaderBar
type ToolbarView struct {
	Widget
}

func NewToolbarView() *ToolbarView {
	return &ToolbarView{Widget: Widget{ptr: C.sf_qt_toolbar_view_new()}}
}

func (tv *ToolbarView) AddTopBar(bar Widget) {
	C.sf_qt_toolbar_view_add_top_bar(tv.ptr, bar.ptr)
}

func (tv *ToolbarView) SetContent(content Widget) {
	C.sf_qt_toolbar_view_set_content(tv.ptr, content.ptr)
}

type HeaderBar struct {
	Widget
}

func NewHeaderBar() *HeaderBar {
	return &HeaderBar{Widget: Widget{ptr: C.sf_qt_header_bar_new()}}
}

func (hb *HeaderBar) SetTitleWidget(w Widget) {
	C.sf_qt_header_bar_set_title_widget(hb.ptr, w.ptr)
}

func (hb *HeaderBar) PackStart(w Widget) {
	C.sf_qt_header_bar_pack_start(hb.ptr, w.ptr)
}

func (hb *HeaderBar) PackEnd(w Widget) {
	C.sf_qt_header_bar_pack_end(hb.ptr, w.ptr)
}

// ViewStack & ViewSwitcher
type ViewStack struct {
	Widget
}

func NewViewStack() *ViewStack {
	return &ViewStack{Widget: Widget{ptr: C.sf_qt_view_stack_new()}}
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
	C.sf_qt_view_stack_add_page(vs.ptr, child.ptr, cName, cTitle, cIcon)
}

func (vs *ViewStack) SetVisibleChildName(name string) {
	cName := C.CString(name)
	defer C.free(unsafe.Pointer(cName))
	C.sf_qt_view_stack_set_visible_name(vs.ptr, cName)
}

func NewViewSwitcher(stack *ViewStack) Widget {
	return Widget{ptr: C.sf_qt_view_switcher_new(stack.ptr)}
}

// Banner displays a collapsible notification bar at the top of the window.
type Banner struct {
	Widget
}

func NewBanner(title string) *Banner {
	cTitle := C.CString(title)
	defer C.free(unsafe.Pointer(cTitle))
	return &Banner{Widget: Widget{ptr: C.sf_qt_banner_new(cTitle)}}
}

func (b *Banner) SetTitle(title string) {
	cTitle := C.CString(title)
	defer C.free(unsafe.Pointer(cTitle))
	C.sf_qt_banner_set_title(b.ptr, cTitle)
}

func (b *Banner) SetButtonLabel(label string) {
	cLbl := C.CString(label)
	defer C.free(unsafe.Pointer(cLbl))
	C.sf_qt_banner_set_button_label(b.ptr, cLbl)
}

func (b *Banner) SetRevealed(revealed bool) {
	C.sf_qt_banner_set_revealed(b.ptr, boolToCInt(revealed))
}

func (b *Banner) OnButtonClicked(fn func()) {
	id := registerSignalCB(fn)
	C.sf_qt_banner_on_button_clicked(b.ptr, C.uintptr_t(id))
}

// StatusPage displays a centered welcome/empty state with icon, title, description, and action child.
type StatusPage struct {
	Widget
}

func NewStatusPage(iconName, title, description string) *StatusPage {
	cIcon := C.CString(iconName)
	cTitle := C.CString(title)
	cDesc := C.CString(description)
	defer func() {
		C.free(unsafe.Pointer(cIcon))
		C.free(unsafe.Pointer(cTitle))
		C.free(unsafe.Pointer(cDesc))
	}()
	return &StatusPage{Widget: Widget{ptr: C.sf_qt_status_page_new(cIcon, cTitle, cDesc)}}
}

func (sp *StatusPage) SetChild(child Widget) {
	C.sf_qt_status_page_set_child(sp.ptr, child.ptr)
}

// Box wraps a horizontal or vertical QFrame + QBoxLayout.
type Box struct {
	Widget
}

func NewBox(orient Orientation, spacing int) *Box {
	vert := 0
	if orient == Vertical {
		vert = 1
	}
	return &Box{Widget: Widget{ptr: C.sf_qt_box_new(C.int(vert), C.int(spacing))}}
}

func (b *Box) Append(child Widget) {
	C.sf_qt_box_append(b.ptr, child.ptr)
}

func (b *Box) Clear() {
	C.sf_qt_box_clear(b.ptr)
}

// ScrolledWindow, Clamp, Separator
type ScrolledWindow struct {
	Widget
}

func NewScrolledWindow(child Widget) *ScrolledWindow {
	return &ScrolledWindow{Widget: Widget{ptr: C.sf_qt_scroll_area_new(child.ptr)}}
}

func NewClamp(maxSize int, child Widget) Widget {
	return Widget{ptr: C.sf_qt_clamp_new(C.int(maxSize), child.ptr)}
}

func NewSeparator() Widget {
	return Widget{ptr: C.sf_qt_separator_new()}
}

// Label wraps QLabel.
type Label struct {
	Widget
}

func NewLabel(text string) *Label {
	cTxt := C.CString(text)
	defer C.free(unsafe.Pointer(cTxt))
	return &Label{Widget: Widget{ptr: C.sf_qt_label_new(cTxt)}}
}

func (l *Label) SetText(text string) {
	cTxt := C.CString(text)
	defer C.free(unsafe.Pointer(cTxt))
	C.sf_qt_label_set_text(l.ptr, cTxt)
}

func (l *Label) SetWrap(wrap bool) {
	C.sf_qt_label_set_wrap(l.ptr, boolToCInt(wrap))
}

func (l *Label) SetSelectable(sel bool) {
	C.sf_qt_label_set_selectable(l.ptr, boolToCInt(sel))
}

func (l *Label) SetXAlign(x float32) {
	C.sf_qt_label_set_xalign(l.ptr, C.float(x))
}

// Button & ToggleButton
type Button struct {
	Widget
}

func NewButton(label string) *Button {
	cLbl := C.CString(label)
	defer C.free(unsafe.Pointer(cLbl))
	return &Button{Widget: Widget{ptr: C.sf_qt_button_new(cLbl)}}
}

func NewIconButton(iconName string) *Button {
	cIcon := C.CString(iconName)
	defer C.free(unsafe.Pointer(cIcon))
	return &Button{Widget: Widget{ptr: C.sf_qt_icon_button_new(cIcon)}}
}

func (b *Button) SetLabel(label string) {
	cLbl := C.CString(label)
	defer C.free(unsafe.Pointer(cLbl))
	C.sf_qt_button_set_label(b.ptr, cLbl)
}

func (b *Button) OnClicked(fn func()) {
	id := registerSignalCB(fn)
	C.sf_qt_button_on_clicked(b.ptr, C.uintptr_t(id))
}

type ToggleButton struct {
	Widget
}

func NewIconToggleButton(iconName string) *ToggleButton {
	cIcon := C.CString(iconName)
	defer C.free(unsafe.Pointer(cIcon))
	return &ToggleButton{Widget: Widget{ptr: C.sf_qt_icon_toggle_button_new(cIcon)}}
}

func (tb *ToggleButton) Active() bool {
	return C.sf_qt_toggle_button_get_active(tb.ptr) != 0
}

func (tb *ToggleButton) SetActive(active bool) {
	C.sf_qt_toggle_button_set_active(tb.ptr, boolToCInt(active))
}

func (tb *ToggleButton) OnToggled(fn func()) {
	id := registerSignalCB(fn)
	C.sf_qt_toggle_button_on_toggled(tb.ptr, C.uintptr_t(id))
}

// Entry wraps QLineEdit.
type Entry struct {
	Widget
}

func NewEntry(placeholder string) *Entry {
	cPh := C.CString(placeholder)
	defer C.free(unsafe.Pointer(cPh))
	return &Entry{Widget: Widget{ptr: C.sf_qt_entry_new(cPh)}}
}

func (e *Entry) Text() string {
	cTxt := C.sf_qt_entry_get_text(e.ptr)
	if cTxt == nil {
		return ""
	}
	defer C.free(unsafe.Pointer(cTxt))
	return C.GoString(cTxt)
}

func (e *Entry) SetText(text string) {
	cTxt := C.CString(text)
	defer C.free(unsafe.Pointer(cTxt))
	C.sf_qt_entry_set_text(e.ptr, cTxt)
}

func (e *Entry) OnActivate(fn func()) {
	id := registerSignalCB(fn)
	C.sf_qt_entry_on_activate(e.ptr, C.uintptr_t(id))
}

// ProgressBar & Image
type ProgressBar struct {
	Widget
}

func NewProgressBar() *ProgressBar {
	return &ProgressBar{Widget: Widget{ptr: C.sf_qt_progress_bar_new()}}
}

func (pb *ProgressBar) SetFraction(f float64) {
	C.sf_qt_progress_bar_set_fraction(pb.ptr, C.double(f))
}

func NewImageFromFile(path string, pixelSize int) Widget {
	cPath := C.CString(path)
	defer C.free(unsafe.Pointer(cPath))
	return Widget{ptr: C.sf_qt_image_from_file(cPath, C.int(pixelSize))}
}

func NewImageFromIcon(iconName string, pixelSize int) Widget {
	cIcon := C.CString(iconName)
	defer C.free(unsafe.Pointer(cIcon))
	return Widget{ptr: C.sf_qt_image_from_icon(cIcon, C.int(pixelSize))}
}

// Preferences Widgets
type PreferencesPage struct {
	Widget
}

func NewPreferencesPage() *PreferencesPage {
	return &PreferencesPage{Widget: Widget{ptr: C.sf_qt_prefs_page_new()}}
}

func (pp *PreferencesPage) AddGroup(grp *PreferencesGroup) {
	C.sf_qt_prefs_page_add_group(pp.ptr, grp.ptr)
}

type PreferencesGroup struct {
	Widget
}

func NewPreferencesGroup(title, description string) *PreferencesGroup {
	cTitle := C.CString(title)
	cDesc := C.CString(description)
	defer func() {
		C.free(unsafe.Pointer(cTitle))
		C.free(unsafe.Pointer(cDesc))
	}()
	return &PreferencesGroup{Widget: Widget{ptr: C.sf_qt_prefs_group_new(cTitle, cDesc)}}
}

func (pg *PreferencesGroup) Add(row Widget) {
	C.sf_qt_prefs_group_add(pg.ptr, row.ptr)
}

type ActionRow struct {
	Widget
}

func NewActionRow(title, subtitle string) *ActionRow {
	cTitle := C.CString(title)
	cSub := C.CString(subtitle)
	defer func() {
		C.free(unsafe.Pointer(cTitle))
		C.free(unsafe.Pointer(cSub))
	}()
	return &ActionRow{Widget: Widget{ptr: C.sf_qt_action_row_new(cTitle, cSub)}}
}

func (ar *ActionRow) SetSubtitle(subtitle string) {
	cSub := C.CString(subtitle)
	defer C.free(unsafe.Pointer(cSub))
	C.sf_qt_action_row_set_subtitle(ar.ptr, cSub)
}

func (ar *ActionRow) AddSuffix(w Widget) {
	C.sf_qt_action_row_add_suffix(ar.ptr, w.ptr)
}

type SwitchRow struct {
	Widget
}

func NewSwitchRow(title, subtitle string) *SwitchRow {
	cTitle := C.CString(title)
	cSub := C.CString(subtitle)
	defer func() {
		C.free(unsafe.Pointer(cTitle))
		C.free(unsafe.Pointer(cSub))
	}()
	return &SwitchRow{Widget: Widget{ptr: C.sf_qt_switch_row_new(cTitle, cSub)}}
}

func (sr *SwitchRow) Active() bool {
	return C.sf_qt_switch_row_get_active(sr.ptr) != 0
}

func (sr *SwitchRow) SetActive(active bool) {
	C.sf_qt_switch_row_set_active(sr.ptr, boolToCInt(active))
}

func (sr *SwitchRow) OnChanged(fn func()) {
	id := registerSignalCB(fn)
	C.sf_qt_switch_row_on_changed(sr.ptr, C.uintptr_t(id))
}

type DropDown struct {
	Widget
}

func NewDropDown(options []string) *DropDown {
	if len(options) == 0 {
		return &DropDown{Widget: Widget{ptr: C.sf_qt_dropdown_new(nil, 0)}}
	}
	cArr := make([]*C.char, len(options))
	for i, s := range options {
		cArr[i] = C.CString(s)
	}
	defer func() {
		for _, p := range cArr {
			C.free(unsafe.Pointer(p))
		}
	}()
	return &DropDown{Widget: Widget{ptr: C.sf_qt_dropdown_new((**C.char)(unsafe.Pointer(&cArr[0])), C.int(len(options)))}}
}

func (dd *DropDown) Selected() int {
	return int(C.sf_qt_dropdown_get_selected(dd.ptr))
}

func (dd *DropDown) SetSelected(idx int) {
	C.sf_qt_dropdown_set_selected(dd.ptr, C.int(idx))
}

func (dd *DropDown) OnChanged(fn func()) {
	id := registerSignalCB(fn)
	C.sf_qt_dropdown_on_changed(dd.ptr, C.uintptr_t(id))
}

// QClipboard helpers
func WatchClipboardText(onText func(string)) {
	id := registerClipTextCB(onText)
	C.sf_qt_clipboard_watch_text(C.uintptr_t(id))
}

func SetClipboardText(text string) {
	cTxt := C.CString(text)
	defer C.free(unsafe.Pointer(cTxt))
	C.sf_qt_clipboard_set_text(cTxt)
}

func SetClipboardPNG(pngBytes []byte) {
	if len(pngBytes) == 0 {
		return
	}
	C.sf_qt_clipboard_set_png(unsafe.Pointer(&pngBytes[0]), C.size_t(len(pngBytes)))
}

func boolToCInt(v bool) C.int {
	if v {
		return 1
	}
	return 0
}
