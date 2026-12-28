package secretstore

import (
	"bytes"
	"errors"
	"os"
	"testing"
)

func TestNativeCredentialStore(t *testing.T) {
	if os.Getenv("QWORK_TEST_CREDENTIAL_STORE") != "1" {
		t.Skip("needs a disposable user credential store")
	}
	if err := Available(); err != nil {
		t.Fatal(err)
	}
	data := bytes.Repeat([]byte("synthetic-login-data"), 600)
	ref, err := Create("native-test", data)
	if err != nil {
		t.Fatal(err)
	}
	defer Delete("native-test", ref)
	if _, err := Read("different-endpoint", ref); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("incorrect scope", err)
	}
	if err := Delete("native-test", ref); err != nil {
		t.Fatal(err)
	}
	if _, err := Read("native-test", ref); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("credential still available", err)
	}
}
