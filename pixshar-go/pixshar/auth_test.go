package pixshar

import (
	"context"
	"encoding/base64"
	"testing"
)

func TestBetterAuthCredentialCompatibility(t *testing.T) {
	// Produced by Node's scryptSync with the BetterAuth parameters.
	const stored = "0123456789abcdef0123456789abcdef:6e8cc5834592cbd50864bc312673517d74bcede6b4cd298225101ac71fda3cf2c30f632eae0c396f2c7b3703a1ff5e419a9d0ceef44f8fd668b8a686c4ee98ef"
	app := &App{HashSlots: make(chan struct{}, 1)}
	for _, password := range []string{"  Ｎew password  ", "  New password  "} {
		if !app.verify(context.Background(), password, stored) {
			t.Fatal("restored credential does not verify")
		}
	}
	if app.verify(context.Background(), "New password", stored) {
		t.Fatal("password whitespace was discarded")
	}
}

func TestGalleryPasswordEnvelope(t *testing.T) {
	app := &App{EncryptionKey: "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"}
	password := "  Gallery £  "
	encoded, err := app.encrypt(password)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := app.decrypt(encoded)
	if err != nil || decoded != password {
		t.Fatal("encrypted password did not round trip")
	}
	if _, err := app.decrypt(encoded[:len(encoded)-2]); err == nil {
		t.Fatal("corrupt encryption tag accepted")
	}
	legacy, err := app.decrypt(password)
	if err != nil || legacy != password {
		t.Fatal("plain legacy gallery credential changed")
	}
}

func TestLegacyTokenSignature(t *testing.T) {
	app := &App{Secret: "0123456789abcdef0123456789abcdef"}
	const token = "test-token"
	expected := "D9hw9kqs2A8R3ukkmgrFJaL1qsgCIFd6/+KLm8jy/W4="
	if received := app.mac(token, base64.StdEncoding); received != expected {
		t.Fatalf("legacy signature = %q", received)
	}
}
