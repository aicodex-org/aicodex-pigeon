package gateway

import (
	"strings"
	"testing"
)

func TestReadServedRequiresPigeon(t *testing.T) {
	for _, body := range []string{
		`{"name":"magpie","pid":42,"serves":"app","window":true}`,
		`{"name":"magpie","product":"magpie","pid":42}`,
		`{"name":"magpie","product":"pigeon","pid":42`,
	} {
		if got := ReadServed(strings.NewReader(body)); got != (Served{}) {
			t.Errorf("foreign or malformed gateway %q was accepted: %+v", body, got)
		}
	}
	body := strings.NewReader(`{"name":"magpie","product":"pigeon","pid":42,"version":"0.1.0","serves":"app","window":true}`)
	want := Served{Running: true, Window: true, Version: "0.1.0", Pid: 42, Serves: "app"}
	if got := ReadServed(body); got != want {
		t.Errorf("Pigeon gateway = %+v, want %+v", got, want)
	}
}
