package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCheckHost(t *testing.T) {
	for _, ok := range []string{"https://zos.example.com", "https://192.0.2.10:443", "http://zos:80/", "192.0.2.10", "192.0.2.10:443", "zos.example.com"} {
		if err := CheckHost(ok); err != nil {
			t.Errorf("CheckHost(%q) = %v, want nil", ok, err)
		}
	}
	for _, bad := range []string{"ftp://zos", "https://", ""} {
		err := CheckHost(bad)
		if err == nil {
			t.Errorf("CheckHost(%q) = nil, want an error", bad)
			continue
		}
		if !strings.Contains(err.Error(), "https://") || strings.Contains(err.Error(), "https://ftp") {
			t.Errorf("CheckHost(%q) = %q, want it to show the https:// form", bad, err)
		}
	}
}

// A host without a scheme, as Zowe profiles write it, gets https:// — and the
// separate port is appended after it.
func TestLoadAddsHTTPSToAHostWithoutScheme(t *testing.T) {
	for host, want := range map[string]string{
		"192.0.2.10":             "https://192.0.2.10:443",
		"192.0.2.10:10443":       "https://192.0.2.10:10443",
		"http://zos.example.com": "http://zos.example.com:443",
	} {
		path := filepath.Join(t.TempDir(), "c.yaml")
		_ = os.WriteFile(path, []byte("servers:\n  - name: MAIN\n    host: "+host+"\n    port: 443\n    user: U\n"), 0o600)
		cfg, err := Load(path)
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if got := cfg.Systems[0].Host; got != want {
			t.Errorf("host %q loads as %q, want %q", host, got, want)
		}
	}
}
