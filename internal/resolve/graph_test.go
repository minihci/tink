package resolve

import (
	"math/rand"
	"strings"
	"testing"
)

func names(rs []Resource) []string {
	out := make([]string, len(rs))
	for i, r := range rs {
		out[i] = r.Name
	}
	return out
}

func inLevel(levels [][]Resource, level int, name string) bool {
	if level >= len(levels) {
		return false
	}
	for _, r := range levels[level] {
		if r.Name == name {
			return true
		}
	}
	return false
}

func TestLevels_StructuralDependencyFromProjectAndProfiles(t *testing.T) {
	resources := []Resource{
		{Kind: KindInstance, Name: "app", Project: "myproj", Profiles: []string{"web"}},
		{Kind: KindProfile, Name: "web", Project: "myproj"},
		{Kind: KindProject, Name: "myproj"},
	}
	levels, err := Levels(resources)
	if err != nil {
		t.Fatalf("Levels() error = %v", err)
	}
	if !inLevel(levels, 0, "myproj") {
		t.Errorf("expected myproj in level 0, got %v", levels)
	}
	if !inLevel(levels, 1, "web") {
		t.Errorf("expected web in level 1, got %v", levels)
	}
	if !inLevel(levels, 2, "app") {
		t.Errorf("expected app in level 2, got %v", levels)
	}
}

func TestLevels_StructuralDependencyFromDeviceSource(t *testing.T) {
	resources := []Resource{
		{
			Kind: KindInstance, Name: "db",
			Devices: map[string]map[string]string{
				"data": {"type": "disk", "source": "db-data"},
			},
		},
		{Kind: KindStorageVolume, Name: "db-data"},
	}
	levels, err := Levels(resources)
	if err != nil {
		t.Fatalf("Levels() error = %v", err)
	}
	if !inLevel(levels, 0, "db-data") {
		t.Errorf("expected db-data in level 0, got %v", levels)
	}
	if !inLevel(levels, 1, "db") {
		t.Errorf("expected db in level 1, got %v", levels)
	}
}

func TestLevels_StructuralDependencyFromImageName(t *testing.T) {
	resources := []Resource{
		{Kind: KindInstance, Name: "haos-test", Image: "haos-image"},
		{Kind: KindImage, Name: "haos-image", Alias: "haos-x86-64-18.3"},
	}
	levels, err := Levels(resources)
	if err != nil {
		t.Fatalf("Levels() error = %v", err)
	}
	if !inLevel(levels, 0, "haos-image") {
		t.Errorf("expected haos-image in level 0, got %v", levels)
	}
	if !inLevel(levels, 1, "haos-test") {
		t.Errorf("expected haos-test in level 1, got %v", levels)
	}
}

// Regression test for a real design flaw caught live: an instance's
// Image and an image resource's own Alias started out as two
// independently-typed strings that had to be kept in sync by hand, with
// nothing tying them together but coincidence. resolveImageAlias fixes
// this by letting Image name the image resource itself (its Name, same
// as every other structural reference) and rewriting it to the real
// Alias once the dependency graph is built.
func TestLevels_ImageRewrittenToRealAliasAfterDependenciesComputed(t *testing.T) {
	resources := []Resource{
		{Kind: KindInstance, Name: "haos-test", Image: "haos-image"},
		{Kind: KindImage, Name: "haos-image", Alias: "haos-x86-64-18.3"},
	}
	if _, err := Levels(resources); err != nil {
		t.Fatalf("Levels() error = %v", err)
	}
	if resources[0].Image != "haos-x86-64-18.3" {
		t.Errorf("instance's Image = %q, want rewritten to the image resource's own Alias %q", resources[0].Image, "haos-x86-64-18.3")
	}
}

func TestLevels_ImageLiteralReferencePassesThroughUnchanged(t *testing.T) {
	// The normal case for a container: Image names a remote reference,
	// not any local resource -- no dependency, and left exactly as
	// written.
	resources := []Resource{
		{Kind: KindInstance, Name: "app", Image: "docker-oci:library/redis:7-alpine"},
		{Kind: KindImage, Name: "haos-image", Alias: "haos-x86-64-18.3"},
	}
	levels, err := Levels(resources)
	if err != nil {
		t.Fatalf("Levels() error = %v", err)
	}
	if len(levels) != 1 {
		t.Fatalf("expected both independent resources in a single level, got %d levels: %v", len(levels), levels)
	}
	if resources[0].Image != "docker-oci:library/redis:7-alpine" {
		t.Errorf("instance's Image = %q, want left unchanged", resources[0].Image)
	}
}

func TestLevels_StructuralDependencyFromFileInstance(t *testing.T) {
	resources := []Resource{
		{Kind: KindFile, Name: "caddyfile", Instance: "caddy", Path: "/etc/caddy/Caddyfile"},
		{Kind: KindInstance, Name: "caddy"},
	}
	levels, err := Levels(resources)
	if err != nil {
		t.Fatalf("Levels() error = %v", err)
	}
	if !inLevel(levels, 0, "caddy") {
		t.Errorf("expected caddy in level 0, got %v", levels)
	}
	if !inLevel(levels, 1, "caddyfile") {
		t.Errorf("expected caddyfile in level 1, got %v", levels)
	}
}

// Regression test for a real bug caught live: a file resource with no
// project of its own silently targeted the daemon's default project
// instead of its target instance's real one -- the exact same class of
// mistake as the incus-apply#68 bug this whole exploration started
// from, just made by hand in a YAML file instead of by that tool's own
// code. Fixed by inheriting the project from the referenced instance
// rather than trusting every file resource to redeclare it.
func TestLevels_FileInheritsProjectFromInstance(t *testing.T) {
	resources := []Resource{
		{Kind: KindInstance, Name: "caddy", Project: "myproj"},
		{Kind: KindFile, Name: "caddyfile", Instance: "caddy", Path: "/etc/caddy/Caddyfile"},
	}
	if _, err := Levels(resources); err != nil {
		t.Fatalf("Levels() error = %v", err)
	}
	if resources[1].Project != "myproj" {
		t.Errorf("file resource's Project = %q, want inherited %q", resources[1].Project, "myproj")
	}
}

func TestLevels_FileProjectNotOverriddenWhenExplicitlySet(t *testing.T) {
	resources := []Resource{
		{Kind: KindInstance, Name: "caddy", Project: "myproj"},
		{Kind: KindFile, Name: "caddyfile", Instance: "caddy", Path: "/etc/caddy/Caddyfile", Project: "other-proj"},
	}
	if _, err := Levels(resources); err != nil {
		t.Fatalf("Levels() error = %v", err)
	}
	if resources[1].Project != "other-proj" {
		t.Errorf("file resource's Project = %q, want explicit %q preserved", resources[1].Project, "other-proj")
	}
}

func TestLevels_ExecInheritsProjectFromInstance(t *testing.T) {
	resources := []Resource{
		{Kind: KindInstance, Name: "caddy", Project: "myproj"},
		{Kind: KindExec, Name: "caddy-reload", Instance: "caddy", Command: []string{"caddy", "reload"}, Check: []string{"true"}},
	}
	if _, err := Levels(resources); err != nil {
		t.Fatalf("Levels() error = %v", err)
	}
	if resources[1].Project != "myproj" {
		t.Errorf("exec resource's Project = %q, want inherited %q", resources[1].Project, "myproj")
	}
}

func TestLevels_ExplicitDependsOn(t *testing.T) {
	resources := []Resource{
		{Kind: KindInstance, Name: "app", DependsOn: []string{"db", "redis"}},
		{Kind: KindInstance, Name: "db"},
		{Kind: KindInstance, Name: "redis"},
	}
	levels, err := Levels(resources)
	if err != nil {
		t.Fatalf("Levels() error = %v", err)
	}
	if len(levels) != 2 {
		t.Fatalf("expected 2 levels, got %d: %v", len(levels), levels)
	}
	if !inLevel(levels, 0, "db") || !inLevel(levels, 0, "redis") {
		t.Errorf("expected db and redis both in level 0 (parallel, independent), got %v", levels[0])
	}
	if !inLevel(levels, 1, "app") {
		t.Errorf("expected app in level 1, got %v", levels)
	}
}

func TestLevels_IndependentResourcesShareALevel(t *testing.T) {
	// The real proof this matters: unrelated resources should be able to
	// run in parallel, not be serialized just because they appeared in
	// the same file. This is what we actually watched Terraform do
	// against the real nextcloud-tink-test stack.
	resources := []Resource{
		{Kind: KindInstance, Name: "redis"},
		{Kind: KindInstance, Name: "db"},
		{Kind: KindInstance, Name: "caddy"},
	}
	levels, err := Levels(resources)
	if err != nil {
		t.Fatalf("Levels() error = %v", err)
	}
	if len(levels) != 1 {
		t.Fatalf("expected all 3 independent instances in a single level, got %d levels: %v", len(levels), levels)
	}
}

func TestLevels_DetectsCycle(t *testing.T) {
	resources := []Resource{
		{Kind: KindInstance, Name: "a", DependsOn: []string{"b"}},
		{Kind: KindInstance, Name: "b", DependsOn: []string{"a"}},
	}
	if _, err := Levels(resources); err == nil {
		t.Error("expected an error for a cyclic dependency")
	}
}

func TestLevels_RejectsDuplicateNames(t *testing.T) {
	resources := []Resource{
		{Kind: KindInstance, Name: "dup"},
		{Kind: KindProfile, Name: "dup"},
	}
	if _, err := Levels(resources); err == nil {
		t.Error("expected an error for duplicate resource names")
	}
}

func TestLevels_KindPriorityBreaksTiesWithinALevel(t *testing.T) {
	resources := []Resource{
		{Kind: KindInstance, Name: "app", Project: "myproj"},
		{Kind: KindProject, Name: "myproj"},
	}
	levels, err := Levels(resources)
	if err != nil {
		t.Fatalf("Levels() error = %v", err)
	}
	if got := names(levels[0]); len(got) != 1 || got[0] != "myproj" {
		t.Errorf("level 0 = %v, want [myproj]", got)
	}
}

// A level is built by ranging over a map, which Go deliberately randomises, so resources of the same kind with nothing between them
// came out in a different order on each run and `plan` printed them that way. The order is now kind priority, then name.
func TestLevels_OrderWithinALevelIsKindThenNameWhateverTheInputOrder(t *testing.T) {
	in := []Resource{
		{Kind: KindInstance, Name: "app"},
		{Kind: KindStorageVolume, Name: "zeta"},
		{Kind: KindProfile, Name: "mid"},
		{Kind: KindStorageVolume, Name: "alpha"},
		{Kind: KindProject, Name: "zz-proj"},
		{Kind: KindProfile, Name: "beta"},
		{Kind: KindStorageVolume, Name: "gamma"},
	}
	// project (priority 0) first although its name sorts last; then profiles and volumes (priority 1) by name; then the instance (2)
	want := "zz-proj alpha beta gamma mid zeta app"
	rng := rand.New(rand.NewSource(1))
	for run := 0; run < 60; run++ {
		shuffled := append([]Resource(nil), in...)
		rng.Shuffle(len(shuffled), func(i, j int) { shuffled[i], shuffled[j] = shuffled[j], shuffled[i] })
		levels, err := Levels(shuffled)
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.Join(names(levels[0]), " "); got != want {
			t.Fatalf("run %d: level 0 = %s, want %s", run, got, want)
		}
	}
}

// The message names both documents (#317): Incus keeps a project and an instance in different namespaces, so a reader does not expect the clash.
func TestADuplicateNameSaysWhichTwoKindsCollide(t *testing.T) {
	_, err := Levels([]Resource{
		{Kind: KindStorageVolume, Name: "kuma", Pool: "default"},
		{Kind: KindInstance, Name: "kuma"},
	})
	if err == nil {
		t.Fatal("no error")
	}
	for _, want := range []string{`duplicate resource name "kuma"`, "kind: storage-volume", "kind: instance", "unique across kinds"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the error lacks %q: %v", want, err)
		}
	}
}
