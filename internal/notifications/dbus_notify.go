//go:build linux

package notifications

/*
#cgo pkg-config: gio-2.0
#include <gio/gio.h>
#include <stdlib.h>

static guint32 sf_dbus_notify(const char *app_name, const char *icon_path, const char *summary, const char *body, int silent) {
	GError *err = NULL;
	GDBusConnection *bus = g_bus_get_sync(G_BUS_TYPE_SESSION, NULL, &err);
	if (bus == NULL) {
		if (err != NULL) g_error_free(err);
		return 0;
	}

	GVariantBuilder actions;
	g_variant_builder_init(&actions, G_VARIANT_TYPE("as"));

	GVariantBuilder hints;
	g_variant_builder_init(&hints, G_VARIANT_TYPE("a{sv}"));
	if (silent) {
		g_variant_builder_add(&hints, "{sv}", "suppress-sound", g_variant_new_boolean(TRUE));
	}

	GVariant *res = g_dbus_connection_call_sync(
		bus,
		"org.freedesktop.Notifications",
		"/org/freedesktop/Notifications",
		"org.freedesktop.Notifications",
		"Notify",
		g_variant_new("(susssasa{sv}i)",
			app_name ? app_name : "Samsung Flow",
			(guint32)0,
			icon_path ? icon_path : "",
			summary ? summary : "",
			body ? body : "",
			&actions,
			&hints,
			(gint32)5000
		),
		G_VARIANT_TYPE("(u)"),
		G_DBUS_CALL_FLAGS_NONE,
		1500,
		NULL,
		&err
	);

	guint32 out_id = 0;
	if (res != NULL) {
		g_variant_get(res, "(u)", &out_id);
		g_variant_unref(res);
	} else if (err != NULL) {
		g_error_free(err);
	}
	g_object_unref(bus);
	return out_id;
}

static void sf_dbus_close_notification(guint32 id) {
	if (id == 0) return;
	GError *err = NULL;
	GDBusConnection *bus = g_bus_get_sync(G_BUS_TYPE_SESSION, NULL, &err);
	if (bus == NULL) {
		if (err != NULL) g_error_free(err);
		return;
	}
	GVariant *res = g_dbus_connection_call_sync(
		bus,
		"org.freedesktop.Notifications",
		"/org/freedesktop/Notifications",
		"org.freedesktop.Notifications",
		"CloseNotification",
		g_variant_new("(u)", id),
		NULL,
		G_DBUS_CALL_FLAGS_NONE,
		1000,
		NULL,
		&err
	);
	if (res != NULL) g_variant_unref(res);
	if (err != NULL) g_error_free(err);
	g_object_unref(bus);
}
*/
import "C"

import "unsafe"

// DesktopNotifier emits native Linux desktop notifications via org.freedesktop.Notifications.
type DesktopNotifier interface {
	Notify(iconPath, summary, body string, silent bool) uint32
	Close(id uint32)
}

// DBusNotifier implements DesktopNotifier over the session D-Bus via GIO/GDBus.
type DBusNotifier struct{}

func (DBusNotifier) Notify(iconPath, summary, body string, silent bool) uint32 {
	cApp := C.CString("Samsung Flow")
	cIcon := C.CString(iconPath)
	cSum := C.CString(summary)
	cBody := C.CString(body)
	defer func() {
		C.free(unsafe.Pointer(cApp))
		C.free(unsafe.Pointer(cIcon))
		C.free(unsafe.Pointer(cSum))
		C.free(unsafe.Pointer(cBody))
	}()
	sFlag := C.int(0)
	if silent {
		sFlag = 1
	}
	return uint32(C.sf_dbus_notify(cApp, cIcon, cSum, cBody, sFlag))
}

func (DBusNotifier) Close(id uint32) {
	C.sf_dbus_close_notification(C.guint32(id))
}
