package secretstore

import (
	"context"
	"os"
	"strings"
	"time"

	"github.com/godbus/dbus/v5"
)

// Use the local desktop's Secret Service directly. Never put keys in a
// command line, invoke an unlock prompt or start a bus on a headless host.
type native struct{}

const (
	partSize = maxBytes
	service  = "org.freedesktop.secrets"
	base     = "/org/freedesktop/secrets"
	iface    = "org.freedesktop.Secret."
)

const (
	noBus            availabilityHint = "Cannot connect to the Linux session D-Bus. Start QWork from your desktop session with DBUS_SESSION_BUS_ADDRESS set to a local Unix socket."
	noService        availabilityHint = "Linux Secret Service is missing from this session. Install or start a provider such as GNOME Keyring. On WSL, use a Linux keyring or run the Windows build of QWork."
	noCollection     availabilityHint = "Linux Secret Service has no default keyring. Create a password keyring and set it as default, then retry."
	lockedCollection availabilityHint = "Unlock the default Linux keyring in your password manager and retry."
)

func defaultCollectionError(err error, path dbus.ObjectPath) error {
	if err != nil {
		if e, ok := err.(dbus.Error); ok && e.Name == "org.freedesktop.DBus.Error.ServiceUnknown" {
			return noService
		}
		return ErrUnavailable
	}
	if path == "/" {
		return noCollection
	}
	return nil
}

type secret struct {
	Session     dbus.ObjectPath
	Parameters  []byte
	Value       []byte
	ContentType string
}

func (native) Put(name string, data []byte) error {
	_, err := access(name, data, false)
	return err
}

func (native) Get(name string) ([]byte, error) { return access(name, nil, false) }

func (native) Delete(name string) error {
	_, err := access(name, nil, true)
	return err
}

func access(name string, data []byte, remove bool) ([]byte, error) {
	addr := os.Getenv("DBUS_SESSION_BUS_ADDRESS")
	if !strings.HasPrefix(addr, "unix:") || strings.Contains(addr, ";") {
		return nil, noBus
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, err := dbus.Connect(addr, dbus.WithContext(ctx))
	if err != nil {
		return nil, noBus
	}
	defer conn.Close()
	call := func(path dbus.ObjectPath, method string, args ...any) *dbus.Call {
		return conn.Object(service, path).CallWithContext(ctx, method, 0, args...)
	}
	var collection dbus.ObjectPath
	err = call(base, iface+"Service.ReadAlias", "default").Store(&collection)
	if err := defaultCollectionError(err, collection); err != nil {
		return nil, err
	}
	var locked dbus.Variant
	if call(collection, "org.freedesktop.DBus.Properties.Get", iface+"Collection", "Locked").Store(&locked) != nil {
		return nil, ErrUnavailable
	}
	if locked.Value() == true {
		return nil, lockedCollection
	}
	if locked.Value() != false {
		return nil, ErrUnavailable
	}
	attrs := map[string]string{"application": "qwork", "credential": name}
	var item, prompt dbus.ObjectPath
	if data == nil {
		var items []dbus.ObjectPath
		if call(collection, iface+"Collection.SearchItems", attrs).Store(&items) != nil {
			return nil, ErrUnavailable
		}
		if len(items) == 0 {
			return nil, os.ErrNotExist
		}
		if len(items) != 1 {
			return nil, ErrUnavailable
		}
		item = items[0]
		if remove {
			if call(item, iface+"Item.Delete").Store(&prompt) != nil || prompt != "/" {
				return nil, ErrUnavailable
			}
			return nil, nil
		}
	}
	// The private connection owns the session. Closing it ends the session.
	var output dbus.Variant
	var session dbus.ObjectPath
	if call(base, iface+"Service.OpenSession", "plain", dbus.MakeVariant("")).Store(&output, &session) != nil || session == "/" {
		return nil, ErrUnavailable
	}
	if data != nil {
		props := map[string]dbus.Variant{iface + "Item.Label": dbus.MakeVariant("QWork credential"), iface + "Item.Attributes": dbus.MakeVariant(attrs)}
		value := secret{session, nil, data, "application/octet-stream"}
		if call(collection, iface+"Collection.CreateItem", props, value, false).Store(&item, &prompt) != nil || prompt != "/" || item == "/" {
			return nil, ErrUnavailable
		}
		return nil, nil
	}
	var value secret
	if call(item, iface+"Item.GetSecret", session).Store(&value) != nil || value.Session != session {
		return nil, ErrUnavailable
	}
	return value.Value, nil
}
