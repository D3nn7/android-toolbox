package adb

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"testing"
)

func TestParsePackageListSortsCaseInsensitivelyAndDeduplicates(t *testing.T) {
	// The shape `adb shell pm list packages -3` prints, here with the \r\n
	// older devices produce and an out-of-order, repeated line.
	out := "package:com.whatsapp\r\npackage:org.mozilla.firefox\r\npackage:com.Zeta.app\r\npackage:com.android.chrome\r\npackage:com.whatsapp\r\n"
	got, err := parsePackageList(out)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"com.android.chrome", "com.whatsapp", "com.Zeta.app", "org.mozilla.firefox"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestParsePackageListAcceptsTheDashFFormat(t *testing.T) {
	got, err := parsePackageList("package:/data/app/~~x==/com.foo-y==/base.apk=com.foo\npackage:/system/app/Bar/Bar.apk=com.bar\n")
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"com.bar", "com.foo"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestParsePackageListNoAppsIsNotAnError(t *testing.T) {
	for _, out := range []string{"", "\n", "\r\n\r\n"} {
		got, err := parsePackageList(out)
		if err != nil || len(got) != 0 {
			t.Errorf("%q: got %v, %v; want no packages and no error", out, got, err)
		}
	}
}

// Text that isn't a package list - adb's own complaint, or pm's exception when
// the package service is down - is the error, not "no apps"; but stray noise
// next to real packages is just ignored.
func TestParsePackageListReportsNonPackageOutputAsTheError(t *testing.T) {
	if _, err := parsePackageList("error: device offline\n"); err == nil || err.Error() != "error: device offline" {
		t.Fatalf("got %v, want adb's own message", err)
	}
	if _, err := parsePackageList("Exception occurred while executing 'list':\njava.lang.IllegalStateException: Can't find service: package\n"); err == nil {
		t.Fatal("expected pm's exception text to be reported as an error")
	}
	got, err := parsePackageList("WARNING: linker: something\npackage:com.foo\n")
	if err != nil || !reflect.DeepEqual(got, []string{"com.foo"}) {
		t.Fatalf("got %v, %v", got, err)
	}
}

func TestClientListPackagesEndToEnd(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs a POSIX shell")
	}
	bin := filepath.Join(t.TempDir(), "adb")
	script := `#!/bin/sh
[ "$1" = -s ] && [ "$3" = shell ] || { echo "error: unexpected args: $*"; exit 1; }
case "$4" in
  "pm list packages -3") printf 'package:com.whatsapp\r\npackage:com.android.chrome\r\n' ;;
  "pm list packages") printf 'package:com.whatsapp\r\npackage:android\r\npackage:com.android.chrome\r\n' ;;
  *) echo "error: unexpected command: $4"; exit 1 ;;
esac
`
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	c := New(bin)

	got, err := c.ListPackages(context.Background(), "SERIAL1", false)
	if err != nil || !reflect.DeepEqual(got, []string{"com.android.chrome", "com.whatsapp"}) {
		t.Fatalf("user apps: got %v, %v", got, err)
	}
	got, err = c.ListPackages(context.Background(), "SERIAL1", true)
	if err != nil || !reflect.DeepEqual(got, []string{"android", "com.android.chrome", "com.whatsapp"}) {
		t.Fatalf("with system apps: got %v, %v", got, err)
	}
}

func TestClientListPackagesReportsAdbsOwnErrorText(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs a POSIX shell")
	}
	bin := filepath.Join(t.TempDir(), "adb")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\necho 'error: device offline'\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := New(bin).ListPackages(context.Background(), "SERIAL1", false); err == nil || err.Error() != "error: device offline" {
		t.Fatalf("got %v, want exactly adb's own message", err)
	}
}
