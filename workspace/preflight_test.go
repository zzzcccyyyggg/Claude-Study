package workspace

import "testing"

func TestPlatformCheck(t *testing.T) {
	for _, tc := range []struct {
		text, machine, version        string
		supported, experimental, comm bool
	}{
		{"ID=ubuntu\nVERSION_ID=22.04", "x86_64", "22.04", true, false, true},
		{"ID=ubuntu\nVERSION_ID=22.04", "arm64", "22.04", false, false, true},
		{"ignored\r\n ID = 'ubuntu' \r VERSION_ID = \"24.04\" ", "x86_64", "24.04", true, true, false},
		{"ID=ubuntu\nVERSION_ID=22.04\nVERSION_ID='26.04'", "x86_64", "26.04", true, true, false},
		{"ID=ubuntu\nVERSION_ID=20.04", "x86_64", "20.04", false, false, false},
		{"ID=ubuntu\nVERSION_ID=", "x86_64", "", false, false, false},
		{"ID=ubuntu", "x86_64", "", false, false, true},
		{"ID=other\nVERSION_ID=24.04", "x86_64", "", false, false, true},
		{"", "x86_64", "", false, false, true},
	} {
		want := PlatformCheck{tc.version, tc.supported, tc.experimental, tc.comm}
		if got := CheckPlatform(tc.text, tc.machine); got != want {
			t.Errorf("%q %q: %+v != %+v", tc.text, tc.machine, got, want)
		}
	}
}

func TestCreateChecked(t *testing.T) {
	m := New()
	const os = "ID=ubuntu\nVERSION_ID="
	const arch = "x86_64"
	if _, err := m.CreateChecked(CreateRequest{}, "", arch); err != ErrDenied {
		t.Fatal(err)
	}
	w, err := m.CreateChecked(CreateRequest{}, os+"24.04", arch)
	if err != nil {
		t.Fatal(err)
	}
	req := CreateRequest{Role: Comm, Target: w.ID}
	for _, release := range []string{"", os + "24.04", os + "26.04"} {
		if _, err := m.CreateChecked(req, release, arch); err != ErrDenied {
			t.Fatal(release, err)
		}
	}
	if len(m.List()) != 1 {
		t.Fatal("rejected request allocated resources")
	}
	if _, err := m.CreateChecked(req, os+"22.04", arch); err != nil {
		t.Fatal(err)
	}
}
