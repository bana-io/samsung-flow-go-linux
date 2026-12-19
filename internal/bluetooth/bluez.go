//go:build linux

package bluetooth

/*
#cgo pkg-config: gio-2.0
#include <gio/gio.h>
#include <stdlib.h>

// Queries org.bluez ObjectManager.GetManagedObjects and returns newline-separated rows:
//   MAC|Name|Class|Paired|Connected|UUID1,UUID2,...
static char* sf_bluez_list_devices(char **out_err) {
	GError *err = NULL;
	GDBusConnection *bus = g_bus_get_sync(G_BUS_TYPE_SYSTEM, NULL, &err);
	if (bus == NULL) {
		if (err != NULL) {
			*out_err = g_strdup(err->message);
			g_error_free(err);
		}
		return NULL;
	}
	GVariant *res = g_dbus_connection_call_sync(
		bus,
		"org.bluez",
		"/",
		"org.freedesktop.DBus.ObjectManager",
		"GetManagedObjects",
		NULL,
		G_VARIANT_TYPE("(a{oa{sa{sv}}})"),
		G_DBUS_CALL_FLAGS_NONE,
		3000,
		NULL,
		&err
	);
	if (res == NULL) {
		if (err != NULL) {
			*out_err = g_strdup(err->message);
			g_error_free(err);
		}
		g_object_unref(bus);
		return NULL;
	}

	GString *out = g_string_new("");
	GVariantIter *obj_iter = NULL;
	g_variant_get(res, "(a{oa{sa{sv}}})", &obj_iter);

	const gchar *obj_path = NULL;
	GVariantIter *iface_iter = NULL;
	while (g_variant_iter_loop(obj_iter, "{&oa{sa{sv}}}", &obj_path, &iface_iter)) {
		const gchar *iface_name = NULL;
		GVariant *props = NULL;
		while (g_variant_iter_loop(iface_iter, "{&s@a{sv}}", &iface_name, &props)) {
			if (g_strcmp0(iface_name, "org.bluez.Device1") != 0) {
				continue;
			}
			const gchar *addr = "";
			const gchar *alias = "";
			const gchar *name = "";
			guint32 bt_class = 0;
			gboolean paired = FALSE;
			gboolean connected = FALSE;

			g_variant_lookup(props, "Address", "&s", &addr);
			g_variant_lookup(props, "Alias", "&s", &alias);
			g_variant_lookup(props, "Name", "&s", &name);
			g_variant_lookup(props, "Class", "u", &bt_class);
			g_variant_lookup(props, "Paired", "b", &paired);
			g_variant_lookup(props, "Connected", "b", &connected);

			const gchar *disp = (alias != NULL && alias[0] != '\0') ? alias : name;
			g_string_append_printf(out, "%s\t%s\t%u\t%d\t%d\t",
				addr ? addr : "",
				disp ? disp : "",
				bt_class,
				paired ? 1 : 0,
				connected ? 1 : 0);

			GVariant *uuids_var = g_variant_lookup_value(props, "UUIDs", G_VARIANT_TYPE_STRING_ARRAY);
			if (uuids_var != NULL) {
				gsize n_uuids = 0;
				const gchar **uuids = g_variant_get_strv(uuids_var, &n_uuids);
				for (gsize i = 0; i < n_uuids; i++) {
					if (i > 0) g_string_append_c(out, ',');
					g_string_append(out, uuids[i]);
				}
				g_free(uuids);
				g_variant_unref(uuids_var);
			}
			g_string_append_c(out, '\n');
		}
	}
	g_variant_iter_free(obj_iter);
	g_variant_unref(res);
	g_object_unref(bus);
	return g_string_free(out, FALSE);
}
*/
import "C"

import (
	"context"
	"fmt"
	"net"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Device represents a Classic Bluetooth phone or tablet known to BlueZ.
type Device struct {
	MAC       string   `json:"mac"`
	Name      string   `json:"name"`
	Class     uint32   `json:"class"`
	Paired    bool     `json:"paired"`
	Connected bool     `json:"connected"`
	UUIDs     []string `json:"uuids"`
}

// IsPhoneOrTablet returns true if BlueZ CoD Major Class is Phone (2) or Computer/Tablet, or advertises Samsung Flow UUIDs.
func (d Device) IsPhoneOrTablet() bool {
	for _, u := range d.UUIDs {
		lu := strings.ToUpper(u)
		if lu == UUIDAuthPCTrigger || lu == UUIDAuthPhoneTrigger || lu == UUIDNotification {
			return true
		}
	}
	// Bluetooth Class of Device: bits 8..12 = Major Device Class (2 = Phone)
	major := (d.Class >> 8) & 0x1F
	return major == 2 || major == 1
}

// ListBlueZDevices queries org.bluez over the system D-Bus via GIO (headless-safe, no X11/Wayland needed).
func ListBlueZDevices() ([]Device, error) {
	var cErr *C.char
	cRaw := C.sf_bluez_list_devices(&cErr)
	if cErr != nil {
		msg := C.GoString(cErr)
		C.g_free(C.gpointer(cErr))
		return nil, fmt.Errorf("bluetooth: bluez dbus: %s", msg)
	}
	if cRaw == nil {
		return nil, nil
	}
	raw := C.GoString(cRaw)
	C.g_free(C.gpointer(cRaw))
	return parseBlueZRows(raw), nil
}

func parseBlueZRows(raw string) []Device {
	var out []Device
	for _, line := range strings.Split(raw, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		cols := strings.Split(line, "\t")
		if len(cols) < 6 {
			continue
		}
		cls, _ := strconv.ParseUint(cols[2], 10, 32)
		var uuids []string
		if cols[5] != "" {
			uuids = strings.Split(cols[5], ",")
		}
		d := Device{
			MAC:       strings.ToUpper(strings.TrimSpace(cols[0])),
			Name:      strings.TrimSpace(cols[1]),
			Class:     uint32(cls),
			Paired:    cols[3] == "1",
			Connected: cols[4] == "1",
			UUIDs:     uuids,
		}
		if d.MAC != "" {
			out = append(out, d)
		}
	}
	return out
}

var sdpChannelRe = regexp.MustCompile(`(?i)Channel\s*:\s*(\d+)`)

// ResolveUUIDChannel resolves a Bluetooth RFCOMM service UUID to its dynamic RFCOMM channel (1..30)
// via `sdptool records` if available, or returns candidate channels to probe.
func ResolveUUIDChannel(ctx context.Context, remoteMAC, serviceUUID string) []uint8 {
	if sdptool, err := exec.LookPath("sdptool"); err == nil {
		cctx, cancel := context.WithTimeout(ctx, 4*time.Second)
		out, cErr := exec.CommandContext(cctx, sdptool, "search", "--bdaddr", remoteMAC, serviceUUID).CombinedOutput()
		cancel()
		if cErr == nil {
			if m := sdpChannelRe.FindStringSubmatch(string(out)); len(m) == 2 {
				if ch, pErr := strconv.Atoi(m[1]); pErr == nil && ch >= 1 && ch <= 30 {
					return []uint8{uint8(ch)}
				}
			}
		}
	}
	// Fallback candidate channels commonly allocated by Android RFCOMM listenUsingRfcommWithServiceRecord
	candidates := make([]uint8, 0, 12)
	for ch := uint8(1); ch <= 12; ch++ {
		candidates = append(candidates, ch)
	}
	return candidates
}

// DialServiceUUID resolves serviceUUID on remoteMAC and connects over AF_BLUETOOTH RFCOMM,
// retrying once after 1.0s on ENOENT/ECONNREFUSED just like AuthenticationManager on Windows.
func DialServiceUUID(ctx context.Context, remoteMAC, serviceUUID string) (net.Conn, error) {
	channels := ResolveUUIDChannel(ctx, remoteMAC, serviceUUID)
	var lastErr error
	for attempt := 0; attempt < 2; attempt++ {
		for _, ch := range channels {
			conn, err := DialRFCOMM(ctx, remoteMAC, ch, 4*time.Second)
			if err == nil {
				return conn, nil
			}
			lastErr = err
			if len(channels) > 1 {
				continue
			}
		}
		if attempt == 0 {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(1 * time.Second):
			}
		}
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("bluetooth: unable to connect RFCOMM %s (%s)", remoteMAC, serviceUUID)
	}
	return nil, lastErr
}
