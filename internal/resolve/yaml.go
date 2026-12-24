package resolve

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/lxc/incus/v7/shared/api"
	yaml "go.yaml.in/yaml/v4"

	"github.com/minihci/tink/internal/backupext"
)

// yamlResource is the on-disk shape: multi-document YAML files
// (`---`-separated), one resource per document, discriminated by `kind`.
// Deliberately close to incus-apply's own YAML shape rather than a new
// invention -- familiarity was worth more here than any improvement a
// different shape might buy.
type yamlResource struct {
	Kind      string   `yaml:"kind"`
	Name      string   `yaml:"name"`
	Project   string   `yaml:"project"`
	DependsOn []string `yaml:"depends_on"`
	Image     string   `yaml:"image"`
	Profiles  []string `yaml:"profiles"`
	VM        bool     `yaml:"vm"`
	Ephemeral bool     `yaml:"ephemeral"`
	Pool      string   `yaml:"pool"`

	// Backup-target-only -- see backuptarget.go.
	Location string                       `yaml:"location"`
	Engine   string                       `yaml:"engine"`
	Remote   string                       `yaml:"remote"`
	Config   map[string]string            `yaml:"config"`
	Devices  map[string]map[string]string `yaml:"devices"`

	// Backup-target-only, optional, and only with remote: the server's address and certificate fingerprint -- see Resource.Address.
	Address     string `yaml:"address"`
	Fingerprint string `yaml:"fingerprint"`

	// Network and network-ACL (Description), network-only (Disruptive) -- see Resource.Description and Resource.Disruptive.
	Description string `yaml:"description"`
	Disruptive  bool   `yaml:"disruptive"`

	// Network-ACL-only -- see Resource.Ingress. Incus's own rule type, so a rule pastes in from `incus network acl show` unchanged and an unknown
	// rule field is as much a load error as an unknown resource field.
	Ingress []api.NetworkACLRule `yaml:"ingress"`
	Egress  []api.NetworkACLRule `yaml:"egress"`

	// Storage-volume-only -- see backupext.VolumeBackup.
	Backup *yamlBackup `yaml:"backup"`

	// Stack-only -- see defaults.go.
	Defaults *yamlDefaults `yaml:"defaults"`

	// File-only.
	Instance string `yaml:"instance"`
	Path     string `yaml:"path"`

	// Stack-only (see ownership.go): "explicit" (the default) or "adopt-on-apply".
	Ownership string `yaml:"ownership"`

	// Helper-only (see helperkind.go).
	Network  string   `yaml:"network"`
	Timezone string   `yaml:"timezone"`
	Remotes  []string `yaml:"remotes"`
	Authz    string   `yaml:"authz"`

	Seed    bool   `yaml:"seed"` // file-only -- see Resource.Seed
	Content string `yaml:"content"`
	From    string `yaml:"from"` // read at load time, relative to this YAML file's own directory

	// Shared between File and Instance -- see Resource.Restart's own doc
	// comment.
	Restart bool `yaml:"restart"`

	Update   string `yaml:"update"`
	Snapshot bool   `yaml:"snapshot"`

	// Instance-only: "running" (the default) or "stopped" -- see Resource.State.
	State string `yaml:"state"`
	// The kinds the daemon corrects: the opt-out, with its reason -- see Resource.HealNone.
	Heal *struct {
		None string `yaml:"none"`
	} `yaml:"heal"`

	// Incus-only. Both are argv for the incus binary, e.g. `command: [image,
	// import, /path/to.qcow2, --alias, haos-x86-64]` -- never a shell
	// string, so there's no quoting/escaping question and no way to run
	// anything but the incus CLI itself.
	//
	// Check, Command and Triggers are also exec-only -- see
	// Resource.Check's and Resource.Triggers' own doc comments for what
	// each field means there instead.
	Check    []string `yaml:"check"`
	Command  []string `yaml:"command"`
	Triggers []string `yaml:"triggers"`

	// Exec-only, the third guard: see Resource.Expect.
	Expect *struct {
		Command []string `yaml:"command"`
		Equals  string   `yaml:"equals"`
	} `yaml:"expect"`

	// Exec-only. A duration string (e.g. "45s"), parsed below -- see
	// Resource.Wait's own doc comment for why this is one
	// duration rather than separate attempts/delay fields.
	Wait string `yaml:"wait"`

	// Exec-only. A duration string: how long one guest command may run. See Resource.Timeout.
	Timeout string `yaml:"timeout"`

	// Image-only. Source is read at load time like From above --
	// relative to this YAML file's own directory. Architecture defaults
	// to "x86_64" when left empty. Properties is its own field (not
	// Config above) since an image has no "config" concept in Incus at
	// all -- see Resource.Properties' own doc comment.
	Alias        string            `yaml:"alias"`
	Source       string            `yaml:"source"`
	Architecture string            `yaml:"architecture"`
	Properties   map[string]string `yaml:"properties"`
}

// yamlDefaults is the on-disk shape of a stack's `defaults:`: one section per kind that has something to default. The loader is strict about
// every level of it, like the rest of the file.
type yamlDefaults struct {
	Instance *struct {
		Config  map[string]string            `yaml:"config"`
		Devices map[string]map[string]string `yaml:"devices"`
	} `yaml:"instance"`
	StorageVolume *struct {
		Backup *yamlBackup `yaml:"backup"`
	} `yaml:"storage-volume"`
}

func (d *yamlDefaults) toStackDefaults() *StackDefaults {
	if d == nil {
		return nil
	}
	out := &StackDefaults{}
	if d.Instance != nil {
		out.Instance = &InstanceDefaults{Config: d.Instance.Config, Devices: d.Instance.Devices}
	}
	if d.StorageVolume != nil {
		out.StorageVolume = &VolumeDefaults{Backup: d.StorageVolume.Backup.toVolumeBackup()}
	}
	return out
}

// yamlBackup is the on-disk shape of a volume's backup block.
type yamlBackup struct {
	Snapshots *struct {
		Schedule string `yaml:"schedule"`
		Retain   string `yaml:"retain"`
	} `yaml:"snapshots"`
	Copies []struct {
		Target   string `yaml:"target"`
		Schedule string `yaml:"schedule"`
		Retain   string `yaml:"retain"`
	} `yaml:"copies"`
	Verify yamlVerify `yaml:"verify"`
	None   string     `yaml:"none"`
}

// yamlVerify accepts both `verify: weekly` and
//
//	verify:
//	  every: weekly
//	  check: {image: ..., command: [...], mount: /data}
type yamlVerify struct {
	Every string
	Check *struct {
		Image   string   `yaml:"image"`
		Command []string `yaml:"command"`
		Mount   string   `yaml:"mount"`
	}
}

func (v *yamlVerify) UnmarshalYAML(node *yaml.Node) error {
	switch node.Kind {
	case yaml.ScalarNode:
		return node.Decode(&v.Every)
	case yaml.MappingNode:
		var m struct {
			Every string `yaml:"every"`
			Check *struct {
				Image   string   `yaml:"image"`
				Command []string `yaml:"command"`
				Mount   string   `yaml:"mount"`
			} `yaml:"check"`
		}
		// Load with WithKnownFields, not Decode: Decode would not be strict here, and a misspelled key
		// inside verify would silently drop the check.
		if err := node.Load(&m, yaml.WithKnownFields()); err != nil {
			return err
		}
		v.Every, v.Check = m.Every, m.Check
		return nil
	}
	return fmt.Errorf("line %d: verify must be a cadence (daily, weekly, monthly) or a mapping with every and check", node.Line)
}

func (b *yamlBackup) toVolumeBackup() *backupext.VolumeBackup {
	if b == nil {
		return nil
	}
	out := &backupext.VolumeBackup{None: b.None, Verify: b.Verify.Every}
	if c := b.Verify.Check; c != nil {
		out.VerifyCheck = &backupext.VerifyCheck{Image: c.Image, Command: c.Command, Mount: c.Mount}
	}
	for _, c := range b.Copies {
		out.Copies = append(out.Copies, backupext.BackupCopy{Target: c.Target, Schedule: c.Schedule, Retain: c.Retain})
	}
	if b.Snapshots != nil {
		out.Snapshots = &backupext.SnapshotPolicy{Schedule: b.Snapshots.Schedule, Retain: b.Snapshots.Retain}
	}
	return out
}

// DefaultFile is what tink plan / tink plan apply read when given no
// FILE arguments at all -- "the stack described by this directory,"
// the same role docker-compose.yml or kustomization.yaml play for their
// own tools. Earned that position by being the format two real stacks
// were hand-authored in directly, with no translation step ever
// involved (see docs/resolver-architecture.md's 2026-09-18 update).
const DefaultFile = "tink.yaml"

// LoadFiles loads and concatenates every resource across paths,
// defaulting to []string{DefaultFile} when paths is empty.
func LoadFiles(paths []string) ([]Resource, error) {
	resources, err := loadFiles(paths)
	if err == nil {
		applyStackProject(resources) // the stack's own project, if it names one, for every resource that names none
	}
	return resources, err
}

func loadFiles(paths []string) ([]Resource, error) {
	if len(paths) == 0 {
		paths = []string{DefaultFile}
	}
	var resources []Resource
	for _, path := range paths {
		rs, err := LoadFile(path)
		if err != nil {
			return nil, err
		}
		resources = append(resources, rs...)
	}
	return resources, nil
}

// LoadFile parses one multi-document YAML file into a list of Resources.
// A file resource's `from:` is read now, relative to this YAML
// file's own directory -- matching Terraform's own ${path.module}
// convention for the same problem.
func LoadFile(path string) ([]Resource, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	dir := filepath.Dir(path)
	var resources []Resource
	dec := yaml.NewDecoder(f)
	for {
		// Each document is read as a node first, so that a kind or a key that was removed is answered with what replaced it (retired.go) before
		// the strict decode would call it unknown.
		var node yaml.Node
		if err := dec.Decode(&node); err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		if err := checkRetired(&node); err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		// A field tink does not know is an error, not something to skip: a misspelled key, a wrongly
		// indented block, or a field from a newer tink would otherwise be dropped silently and the stack
		// would converge without it (an app started without its secret, a volume without its backup).
		var doc yamlResource
		if err := node.Load(&doc, yaml.WithKnownFields()); err != nil {
			if strings.Contains(err.Error(), "not found in type") {
				return nil, fmt.Errorf("%s: %w (tink rejects fields it does not know instead of ignoring them: check the spelling and the indentation, and that this tink is new enough)", path, err)
			}
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		if doc.Kind == "" {
			continue // blank document between "---" separators
		}
		r, err := doc.toResource(dir)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		if err := Validate(r); err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		resources = append(resources, r)
	}
	return resources, nil
}

func (d yamlResource) toResource(dir string) (Resource, error) {
	if d.Name == "" {
		return Resource{}, fmt.Errorf("kind %q: name is required", d.Kind)
	}
	kind := Kind(d.Kind)
	if _, ok := kindPriority[kind]; !ok {
		return Resource{}, fmt.Errorf("resource %q: unknown kind %q", d.Name, d.Kind)
	}

	content := d.Content
	if d.From != "" {
		if d.Content != "" {
			return Resource{}, fmt.Errorf("resource %q: content: and from: are mutually exclusive", d.Name)
		}
		src := filepath.Join(dir, d.From)
		data, err := os.ReadFile(src)
		if err != nil {
			return Resource{}, fmt.Errorf("resource %q: reading the file that from: names: %w", d.Name, err)
		}
		content = string(data)
	}

	if kind == KindIncus && (len(d.Check) == 0 || len(d.Command) == 0) {
		return Resource{}, fmt.Errorf("resource %q: kind incus requires both check and command", d.Name)
	}

	var agentTimeout, timeout time.Duration
	if kind == KindExec {
		if d.Instance == "" {
			return Resource{}, fmt.Errorf("resource %q: kind exec requires instance", d.Name)
		}
		if len(d.Command) == 0 {
			return Resource{}, fmt.Errorf("resource %q: kind exec requires command", d.Name)
		}
		guards := 0
		for _, set := range []bool{len(d.Check) > 0, d.Expect != nil, len(d.Triggers) > 0} {
			if set {
				guards++
			}
		}
		if guards == 0 {
			return Resource{}, fmt.Errorf("resource %q: kind exec requires one of check, expect or triggers, to answer \"was this already done\" -- see Resource.Check's, Resource.Expect's and Resource.Triggers' own doc comments", d.Name)
		}
		if guards > 1 {
			return Resource{}, fmt.Errorf("resource %q: kind exec check, expect and triggers are mutually exclusive -- a check re-derives convergence from live reality every time, triggers only when no such check can be written at all", d.Name)
		}
		if d.Expect != nil && (len(d.Expect.Command) == 0 || d.Expect.Equals == "") {
			return Resource{}, fmt.Errorf("resource %q: expect requires both command and equals", d.Name)
		}
		if d.Wait != "" {
			var err error
			agentTimeout, err = time.ParseDuration(d.Wait)
			if err != nil {
				return Resource{}, fmt.Errorf("resource %q: wait: %w", d.Name, err)
			}
			// time.ParseDuration accepts a negative string ("-5s") without
			// complaint, but agentRetry's own <= 0 check treats zero and
			// negative identically ("use the default") -- silently, which
			// would swallow a typo (a stray "-") as if wait: had
			// never been set at all instead of reporting it as the invalid
			// value it actually is.
			if agentTimeout < 0 {
				return Resource{}, fmt.Errorf("resource %q: wait: must not be negative, got %s", d.Name, d.Wait)
			}
		}
		if d.Timeout != "" {
			var err error
			timeout, err = time.ParseDuration(d.Timeout)
			if err != nil {
				return Resource{}, fmt.Errorf("resource %q: timeout: %w", d.Name, err)
			}
			if timeout < 0 {
				return Resource{}, fmt.Errorf("resource %q: timeout: must not be negative, got %s", d.Name, d.Timeout)
			}
		}
	} else if d.Wait != "" {
		return Resource{}, fmt.Errorf("resource %q: wait: is exec-only", d.Name)
	} else if d.Timeout != "" {
		return Resource{}, fmt.Errorf("resource %q: timeout is exec-only", d.Name)
	}

	source := d.Source
	architecture := d.Architecture
	if kind == KindImage {
		if d.Alias == "" || d.Source == "" {
			return Resource{}, fmt.Errorf("resource %q: kind image requires both alias and source", d.Name)
		}
		source = filepath.Join(dir, d.Source)
		if architecture == "" {
			architecture = "x86_64"
		}
	}

	healNone := ""
	if d.Heal != nil {
		if strings.TrimSpace(d.Heal.None) == "" {
			return Resource{}, fmt.Errorf("resource %q: heal: none needs a reason (heal: {none: why the daemon should leave this alone})", d.Name)
		}
		healNone = d.Heal.None
	}

	return Resource{
		Kind:         kind,
		Name:         d.Name,
		Project:      d.Project,
		DependsOn:    d.DependsOn,
		Image:        d.Image,
		Profiles:     d.Profiles,
		VM:           d.VM,
		Ephemeral:    d.Ephemeral,
		Pool:         d.Pool,
		Location:     d.Location,
		Engine:       d.Engine,
		Remote:       d.Remote,
		Address:      d.Address,
		Fingerprint:  d.Fingerprint,
		Backup:       d.Backup.toVolumeBackup(),
		Defaults:     d.Defaults.toStackDefaults(),
		Description:  d.Description,
		Disruptive:   d.Disruptive,
		Ingress:      d.Ingress,
		Egress:       d.Egress,
		Config:       d.Config,
		Devices:      d.Devices,
		Instance:     d.Instance,
		Ownership:    d.Ownership,
		Network:      d.Network,
		Timezone:     d.Timezone,
		Remotes:      d.Remotes,
		Authz:        d.Authz,
		Path:         d.Path,
		Seed:         d.Seed,
		Content:      content,
		Restart:      d.Restart,
		Update:       d.Update,
		Snapshot:     d.Snapshot,
		State:        d.State,
		HealNone:     healNone,
		Check:        d.Check,
		Command:      d.Command,
		Triggers:     d.Triggers,
		Expect:       checkOutputOf(d.Expect),
		Wait:         agentTimeout,
		Timeout:      timeout,
		Alias:        d.Alias,
		Source:       source,
		Architecture: architecture,
		Properties:   d.Properties,
	}, nil
}

// checkOutputOf turns the parsed expect block into the Resource's Expectation, or nil when there is none.
func checkOutputOf(c *struct {
	Command []string `yaml:"command"`
	Equals  string   `yaml:"equals"`
}) *Expectation {
	if c == nil {
		return nil
	}
	return &Expectation{Command: c.Command, Equals: c.Equals}
}
