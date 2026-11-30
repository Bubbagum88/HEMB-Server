package catalog

import (
	"strings"
	"testing"
)

func TestValidateGuest(t *testing.T) {
	ok := Component{ID: "x", Guest: &Guest{Kind: "vm", Why: "a whole OS", Devices: []string{"usb"}}}
	if errs := validateGuest(ok); len(errs) != 0 {
		t.Errorf("%v", errs)
	}
	bad := Component{ID: "x", Guest: &Guest{Kind: "jail", Devices: []string{"floppy"}}}
	errs := validateGuest(bad)
	if len(errs) != 2 || !strings.Contains(errs[0].Error(), "kind") || !strings.Contains(errs[1].Error(), "floppy") {
		t.Errorf("%v", errs)
	}
	if errs := validateGuest(Component{ID: "x", Guest: &Guest{Kind: "vm"}}); len(errs) != 1 {
		t.Errorf("vm without why: %v", errs)
	}
	if (*Guest)(nil).GuestKind() != "lxc" {
		t.Error("default kind")
	}
}
