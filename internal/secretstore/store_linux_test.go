package secretstore

import (
	"errors"
	"testing"

	"github.com/godbus/dbus/v5"
)

func TestAvailableWithoutSessionBus(t *testing.T) {
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", "")
	if err := Available(); err != noBus || !errors.Is(err, ErrUnavailable) {
		t.Fatalf("unexpected availability error %v", err)
	}
}

func TestDefaultCollectionError(t *testing.T) {
	for _, tc := range []struct {
		err  error
		path dbus.ObjectPath
		want error
	}{
		{dbus.Error{Name: "org.freedesktop.DBus.Error.ServiceUnknown", Body: []any{"private"}}, "", noService},
		{errors.New("private"), "/", ErrUnavailable},
		{nil, "/", noCollection},
		{nil, "/collection", nil},
	} {
		if got := defaultCollectionError(tc.err, tc.path); got != tc.want {
			t.Errorf("got %v, want %v", got, tc.want)
		}
	}
}
