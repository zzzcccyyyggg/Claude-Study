package hostinstall

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"wscompute/workspace"
)

func TestNewTargetRootRejectsImplicitOrUnsafeRoots(t *testing.T) {
	base := t.TempDir()
	unsafeParent := base + string(filepath.Separator) + "tmp" + string(filepath.Separator) + ".." + string(filepath.Separator) + "target"
	for _, root := range []string{"", ".", "relative", string(filepath.Separator), unsafeParent, filepath.Join(base, "target") + "\x00x"} {
		if _, err := NewTargetRoot(root); !errors.Is(err, workspace.ErrInvalid) {
			t.Fatalf("accepted target %q: %v", root, err)
		}
	}
	valid := filepath.Join(base, "fixture", "root")
	root, err := NewTargetRoot(valid)
	if err != nil || root.String() != valid {
		t.Fatalf("valid root = %#v, %v", root, err)
	}
}

func TestTargetRootJoinRejectsTraversal(t *testing.T) {
	root, err := NewTargetRoot(filepath.Join(t.TempDir(), "fixture", "root"))
	if err != nil {
		t.Fatal(err)
	}
	if got, err := root.Join("etc/passwd"); err != nil || got != filepath.Join(root.String(), "etc", "passwd") {
		t.Fatalf("join = %q, %v", got, err)
	}
	for _, rel := range []string{"", ".", "../outside", "etc/../../outside", filepath.Join(string(filepath.Separator), "etc", "passwd"), "etc\\passwd", "etc/x\x00y"} {
		if _, err := root.Join(rel); !errors.Is(err, workspace.ErrInvalid) {
			t.Fatalf("accepted relative path %q: %v", rel, err)
		}
	}
}

func TestTargetRootValidateRejectsSymlinkComponents(t *testing.T) {
	base := t.TempDir()
	actual := filepath.Join(base, "actual")
	if err := os.Mkdir(actual, 0700); err != nil {
		t.Fatal(err)
	}
	root, err := NewTargetRoot(actual)
	if err != nil || root.Validate() != nil {
		t.Fatalf("valid target rejected: %v", err)
	}
	alias := filepath.Join(base, "alias")
	if err := os.Symlink(actual, alias); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	linked, err := NewTargetRoot(alias)
	if err != nil {
		t.Fatal(err)
	}
	if err := linked.Validate(); !errors.Is(err, workspace.ErrInvalid) {
		t.Fatalf("symlink target accepted: %v", err)
	}
}

func TestBuildExecutionPlanIsFixedAndDoesNotTouchTarget(t *testing.T) {
	target := filepath.Join(t.TempDir(), "fixture", "root")
	plan, err := BuildExecutionPlan(target, workspace.Command{Name: "set-port", ID: "ws02", Port: 7768})
	if err != nil {
		t.Fatal(err)
	}
	if plan.Target != target || !plan.RequiresRoot || !plan.MutatesHost || len(plan.Steps) != 4 || plan.Steps[0] != "read-host-status" || plan.Steps[len(plan.Steps)-1] != "reload-systemd" {
		t.Fatalf("unexpected plan %#v", plan)
	}
	if _, err := BuildExecutionPlan(target, workspace.Command{Name: "unknown"}); !errors.Is(err, workspace.ErrInvalid) {
		t.Fatalf("unknown command accepted: %v", err)
	}
}

func TestBuildExecutionPlanMarksReadOnlyObservation(t *testing.T) {
	plan, err := BuildExecutionPlan(filepath.Join(t.TempDir(), "fixture", "root"), workspace.Command{Name: "host-status"})
	if err != nil {
		t.Fatal(err)
	}
	if plan.MutatesHost || len(plan.Steps) != 1 || plan.Steps[0] != "read-host-status" {
		t.Fatalf("host-status is mutating: %#v", plan)
	}
}
