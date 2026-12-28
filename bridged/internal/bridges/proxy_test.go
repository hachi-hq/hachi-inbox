package bridges

import (
	"os"
	"path/filepath"
	"testing"
)

func TestMetaProxy(t *testing.T) {
	for _, c := range []struct {
		in, want string
		bad      bool
	}{
		{"", "", false},
		{"  ", "", false},
		{"http://u:p@proxy.example:8080", "http://u:p@proxy.example:8080", false},
		{"socks5://u:p@proxy.example:1080", "socks5://u:p@proxy.example:1080", false},
		// socks5h as socks5: Messenger's encrypted chats (whatsmeow) refuse socks5h and would go out straight.
		{"socks5h://u:p@proxy.example:1080", "socks5://u:p@proxy.example:1080", false},
		{"proxy.example:8080", "", true},
		{"ftp://proxy.example", "", true},
	} {
		t.Setenv(MetaProxyEnv, c.in)
		got, err := MetaProxy()
		if (err != nil) != c.bad || got != c.want {
			t.Errorf("%q: got %q, %v", c.in, got, err)
		}
		// The backup address is written the same way, and is not taken for the first one.
		t.Setenv(MetaProxyEnv, "")
		t.Setenv(MetaProxyBackupEnv, c.in)
		if got, err = MetaProxyBackup(); (err != nil) != c.bad || got != c.want {
			t.Errorf("backup %q: got %q, %v", c.in, got, err)
		}
		if got, err = MetaProxy(); got != "" || err != nil {
			t.Errorf("only a backup %q: got %q, %v", c.in, got, err)
		}
	}
}

func TestUseMetaProxyFile(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(MetaProxyEnv, "")
	if used, err := UseMetaProxyFile(dir); used || err != nil {
		t.Fatalf("no file: %v %v", used, err)
	}
	if err := os.WriteFile(filepath.Join(dir, MetaProxyFile), []byte("socks5://u:p@proxy.example:1080\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if used, err := UseMetaProxyFile(dir); !used || err != nil || os.Getenv(MetaProxyEnv) != "socks5://u:p@proxy.example:1080" {
		t.Fatalf("file: %v %v %q", used, err, os.Getenv(MetaProxyEnv))
	}
	t.Setenv(MetaProxyEnv, "http://from-env:1")
	if used, _ := UseMetaProxyFile(dir); used || os.Getenv(MetaProxyEnv) != "http://from-env:1" {
		t.Fatal("the env did not win over the file")
	}
}
