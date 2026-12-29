package _123

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestTokenOnlyLogin(t *testing.T) {
	var driver Pan123
	if err := json.Unmarshal([]byte(`{"AccessToken":"test-token"}`), driver.GetAddition()); err != nil {
		t.Fatal(err)
	}
	if driver.AccessToken != "test-token" {
		t.Fatal("token was not restored from storage")
	}
	saved, err := json.Marshal(driver.GetAddition())
	if err != nil || !strings.Contains(string(saved), `"AccessToken":"test-token"`) {
		t.Fatalf("token was not persisted: %s (%v)", saved, err)
	}
	if err := driver.Drop(context.Background()); err != nil {
		t.Fatalf("token-only drop should not log out: %v", err)
	}
	if err := driver.login(); err == nil || !strings.Contains(err.Error(), "token expired") {
		t.Fatalf("expected token expiry error, got %v", err)
	}
}
