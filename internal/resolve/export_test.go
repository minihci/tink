package resolve

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	incus "github.com/lxc/incus/v7/client"
	"github.com/lxc/incus/v7/shared/api"
	"github.com/lxc/incus/v7/shared/cliconfig"
	"github.com/minihci/tink/internal/helper"
	"github.com/minihci/tink/internal/instance"
	"github.com/minihci/tink/internal/ownership"
	yaml "go.yaml.in/yaml/v4"
)

// What the image says, and an instance that has copied it (as Incus does at creation) plus a person's changes on top.
var kumaRuntime = ociRuntime{
	Entrypoint: []string{"/usr/bin/dumb-init", "--"},
	Cmd:        []string{"node", "server/server.js"},
	WorkingDir: "/app",
	Env:        []string{"PATH=/usr/bin", "NODE_VERSION=22"},
}

func TestImageDerivedKeysAreTheOnesThatEqualTheImage(t *testing.T) {
	cfg := map[string]string{
		"oci.entrypoint":           "/usr/bin/dumb-init -- node server/server.js", // == Entrypoint + Cmd
		"oci.cwd":                  "/app",
		"oci.uid":                  "0",
		"oci.gid":                  "0",
		"environment.PATH":         "/usr/bin",
		"environment.NODE_VERSION": "20",             // the image says 22: a person changed it
		"environment.TZ":           "America/Denver", // not the image's at all
	}
	got := imageDerivedKeys(cfg, kumaRuntime)
	for _, k := range []string{"oci.entrypoint", "oci.cwd", "oci.uid", "oci.gid", "environment.PATH"} {
		if !got[k] {
			t.Errorf("%s equals what the image says and should be left out of the export", k)
		}
	}
	for _, k := range []string{"environment.NODE_VERSION", "environment.TZ"} {
		if got[k] {
			t.Errorf("%s was written by a person (an override, or not the image's) and must be kept", k)
		}
	}
}

func TestAnOverriddenEntrypointIsKept(t *testing.T) {
	cfg := map[string]string{"oci.entrypoint": "node other.js", "oci.cwd": "/app", "oci.uid": "0", "oci.gid": "0"}
	got := imageDerivedKeys(cfg, kumaRuntime)
	if got["oci.entrypoint"] {
		t.Error("tink run IMAGE CMD overrides oci.entrypoint; the export must keep it")
	}
}

func TestOCIRemoteIsFoundFromTheImageDescription(t *testing.T) {
	env := &imageEnv{conf: &cliconfig.Config{Remotes: map[string]cliconfig.Remote{
		"docker-oci": {Addrs: []string{"https://docker.io"}, Protocol: "oci"},
		"ghcr":       {Addrs: []string{"https://ghcr.io"}, Protocol: "oci"},
		"images":     {Addrs: []string{"https://images.linuxcontainers.org"}, Protocol: "simplestreams"},
	}}}
	if n, _ := ociRemoteFor(env, "docker.io/louislam/uptime-kuma (OCI)"); n != "docker-oci" {
		t.Errorf("docker.io -> %q, want docker-oci", n)
	}
	if n, _ := ociRemoteFor(env, "ghcr.io/home-assistant/home-assistant (OCI)"); n != "ghcr" {
		t.Errorf("ghcr.io -> %q, want ghcr", n)
	}
	if n, _ := ociRemoteFor(env, "registry.example/x (OCI)"); n != "" {
		t.Errorf("an unconfigured registry must not guess a remote, got %q", n)
	}
}

// A client configuration may point docker-oci at a mirror (#267). An instance made before that, or from another machine, says docker.io in its image's
// description; one made through the mirror says the mirror's host (Incus writes the name skopeo reports, client/oci_images.go). Both are docker-oci.
func TestDockerOCIPointedAtAMirrorIsStillFoundForDockerHub(t *testing.T) {
	env := &imageEnv{conf: &cliconfig.Config{Remotes: map[string]cliconfig.Remote{
		"docker-oci": {Addrs: []string{"https://mirror.example.org"}, Protocol: "oci"},
		"ghcr":       {Addrs: []string{"https://ghcr.io"}, Protocol: "oci"},
	}}}
	if n, _ := ociRemoteFor(env, "docker.io/louislam/uptime-kuma (OCI)"); n != "docker-oci" {
		t.Errorf("docker.io with docker-oci as a mirror -> %q, want docker-oci", n)
	}
	if n, _ := ociRemoteFor(env, "mirror.example.org/louislam/uptime-kuma (OCI)"); n != "docker-oci" {
		t.Errorf("the mirror's own host -> %q, want docker-oci", n)
	}
	if n, _ := ociRemoteFor(env, "quay.io/x/y (OCI)"); n != "" {
		t.Errorf("another registry must not become docker-oci, got %q", n)
	}
}

func TestExportWorksOutTheImageWhenDockerOCIIsAMirror(t *testing.T) {
	dir := t.TempDir()
	conf := "remotes:\n  docker-oci:\n    addr: https://mirror.example.org\n    protocol: oci\n    public: true\n"
	if err := os.WriteFile(filepath.Join(dir, "config.yml"), []byte(conf), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("INCUS_CONF", dir)

	s := &exportServer{inst: kumaInstance(), volCfg: map[string]string{}}
	res, err := Export(s, ExportOptions{Project: "tink-play", Instances: []string{"kuma-play"}, Offline: true})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.YAML, "image: docker-oci:louislam/uptime-kuma:2\n") {
		t.Errorf("the image is docker-oci's, wherever docker-oci points:\n%s", res.YAML)
	}
}

// When no remote is configured for the registry an instance was made from, the file says which registry, so the person knows what to add.
func TestExportSaysWhichRegistryHasNoRemote(t *testing.T) {
	inst := kumaInstance()
	inst.Config["image.description"] = "registry.example.org/team/app (OCI)"
	s := &exportServer{inst: inst, volCfg: map[string]string{}}
	res, err := Export(s, ExportOptions{Project: "tink-play", Instances: []string{"kuma-play"}, Offline: true})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.YAML, "no OCI remote is configured for the registry registry.example.org") {
		t.Errorf("the comment must name the registry that has no remote:\n%s", res.YAML)
	}
	if !strings.Contains(strings.Join(res.Notes, "\n"), "registry.example.org") {
		t.Errorf("the note must name it too: %v", res.Notes)
	}
}

// exportServer is a server holding one project, one volume and one instance: what Export reads, and what the plan that checks it reads.
type exportServer struct {
	incus.InstanceServer
	inst   *api.Instance
	volCfg map[string]string
}

// every network a NIC names is on the server (networkref.go)
func (s *exportServer) GetNetwork(name string) (*api.Network, string, error) {
	return &api.Network{Name: name, Managed: true}, "", nil
}

func (s *exportServer) UseProject(string) incus.InstanceServer { return s }

func (s *exportServer) GetInstance(name string) (*api.Instance, string, error) {
	if s.inst == nil || name != s.inst.Name {
		return nil, "", api.StatusErrorf(http.StatusNotFound, "not found")
	}
	return s.inst, "", nil
}

func (s *exportServer) GetProfile(name string) (*api.Profile, string, error) {
	return rootProfile(name), "", nil
}

func (s *exportServer) GetProject(name string) (*api.Project, string, error) {
	return &api.Project{Name: name, ProjectPut: api.ProjectPut{Config: map[string]string{"features.profiles": "false"}}}, "", nil
}

func (s *exportServer) GetStoragePoolVolume(pool, _, name string) (*api.StorageVolume, string, error) {
	return &api.StorageVolume{Name: name, Type: "custom", StorageVolumePut: api.StorageVolumePut{Config: s.volCfg}}, "", nil
}

func kumaInstance() *api.Instance {
	return &api.Instance{
		Name: "kuma-play",
		InstancePut: api.InstancePut{
			Profiles: []string{"default"},
			Config: map[string]string{
				"boot.autorestart":        "true",
				"environment.TZ":          "America/Denver",
				"environment.DB_PASSWORD": "hunter2",
				"image.id":                "louislam/uptime-kuma:2",
				"image.description":       "docker.io/louislam/uptime-kuma (OCI)",
				"volatile.base_image":     "bc73ff04",
				"volatile.container.oci":  "true",
				"volatile.uuid":           "x",
				instance.KeyCommand:       "tink run --name kuma-play -e 'DB_PASSWORD=***' louislam/uptime-kuma:2",
			},
			Devices: map[string]map[string]string{
				"eth0":    {"type": "nic", "network": "incusbr0"},
				"proxy0":  {"type": "proxy", "listen": "tcp:0.0.0.0:3101", "connect": "tcp:127.0.0.1:3001"},
				"volume0": {"type": "disk", "pool": "default", "source": "kuma-data", "path": "/app/data"},
			},
		},
	}
}

func TestExportWritesWhatAPersonSetAndChecksItself(t *testing.T) {
	s := &exportServer{inst: kumaInstance(), volCfg: map[string]string{"volatile.idmap.last": "[]"}}
	res, err := Export(s, ExportOptions{Project: "tink-play", Instances: []string{"kuma-play"}, Offline: true})
	if err != nil {
		t.Fatal(err)
	}
	y := res.YAML

	for _, must := range []string{
		"kind: project\nname: tink-play\n",
		"kind: storage-volume\nname: kuma-data\nproject: tink-play\npool: default\n",
		"kind: instance\nname: kuma-play\nproject: tink-play\nimage: docker-oci:louislam/uptime-kuma:2\n",
		"boot.autorestart: \"true\"",
		"environment.TZ: America/Denver",
		"# created by: tink run --name kuma-play",
		"type: proxy",
	} {
		if !strings.Contains(y, must) {
			t.Errorf("export lacks %q:\n%s", must, y)
		}
	}
	for _, mustNot := range []string{"volatile.", "image.id", "hunter2", instance.KeyCommand} {
		if strings.Contains(y, mustNot) {
			t.Errorf("export must not contain %q:\n%s", mustNot, y)
		}
	}
	if !strings.Contains(y, "environment.DB_PASSWORD: ${secret:kuma-play-db_password}") {
		t.Errorf("a secret-looking value is written as a reference:\n%s", y)
	}
	if !strings.Contains(strings.Join(res.Notes, "\n"), "tink secret set kuma-play-db_password") {
		t.Errorf("a note must say how to add the secret: %v", res.Notes)
	}
	if !res.Verified {
		t.Errorf("the export must plan as no changes against the server it came from: %+v", res.Plans)
	}
	for _, p := range res.Plans {
		if p.Resource.Config != nil || p.Resource.Devices != nil {
			t.Errorf("a plan returned from Export holds the resource's body, which may hold a secret: %+v", p.Resource)
		}
	}
}

func TestTheExportedYAMLLoadsAsAStack(t *testing.T) {
	s := &exportServer{inst: kumaInstance(), volCfg: map[string]string{}}
	res, err := Export(s, ExportOptions{Project: "tink-play", Instances: []string{"kuma-play"}, Offline: true})
	if err != nil {
		t.Fatal(err)
	}
	path := t.TempDir() + "/tink.yaml"
	if err := writeFile(path, res.YAML); err != nil {
		t.Fatal(err)
	}
	rs, err := LoadFile(path)
	if err != nil {
		t.Fatalf("tink must be able to read what tink export wrote: %v\n%s", err, res.YAML)
	}
	if len(rs) != 3 || rs[0].Kind != KindProject || rs[1].Kind != KindStorageVolume || rs[2].Kind != KindInstance {
		t.Fatalf("want project, volume, instance in that order, got %+v", rs)
	}
	if rs[2].Devices["proxy0"]["listen"] != "tcp:0.0.0.0:3101" {
		t.Errorf("devices did not round-trip: %+v", rs[2].Devices)
	}
}

func TestExportOfAnInstanceThatIsNotThereSaysSo(t *testing.T) {
	s := &exportServer{}
	if _, err := Export(s, ExportOptions{Instances: []string{"ghost"}, Offline: true}); err == nil || !strings.Contains(err.Error(), `"ghost" does not exist`) {
		t.Errorf("err = %v", err)
	}
	if _, err := Export(s, ExportOptions{Offline: true}); err == nil {
		t.Error("exporting nothing is a mistake to catch")
	}
}

func TestRenderedScalarsAreQuotedWhereYAMLWouldReadThemAsSomethingElse(t *testing.T) {
	for _, v := range []string{"true", "3101", "null", "a: b", "", "#x", "tcp:0.0.0.0:3101", "256MiB"} {
		var back string
		if err := yaml.Unmarshal([]byte("k: "+scalar(v)+"\n"), &struct {
			K *string `yaml:"k"`
		}{&back}); err != nil {
			t.Errorf("%q: %v", v, err)
			continue
		}
		if back != v {
			t.Errorf("scalar(%q) reads back as %q", v, back)
		}
	}
}

func writeFile(path, content string) error { return os.WriteFile(path, []byte(content), 0o600) }

// A volume's settings (size, initial.uid...) are written back as config: and the file loads; --user made them matter (found live: a stack rebuilt from
// an export had root-owned volumes and the app could not open its database).
func TestAVolumeWithConfigExportsAsAFileTinkCanLoad(t *testing.T) {
	s := &exportServer{inst: kumaInstance(), volCfg: map[string]string{"size": "1GiB", "initial.uid": "1000", "volatile.idmap.last": "[]", "user.tink.outcome.backup.copy.nas.copied-at": "2026-10-09T00:00:00Z", "user.tink.intent.stack": "s"}}
	res, err := Export(s, ExportOptions{Project: "tink-play", Instances: []string{"kuma-play"}, Offline: true})
	if err != nil {
		t.Fatal(err)
	}
	path := t.TempDir() + "/tink.yaml"
	if err := writeFile(path, res.YAML); err != nil {
		t.Fatal(err)
	}
	rs, err := LoadFile(path)
	if err != nil {
		t.Fatalf("the export must load: %v\n%s", err, res.YAML)
	}
	if got := rs[1].Config; got["initial.uid"] != "1000" || got["size"] != "1GiB" || len(got) != 2 {
		t.Errorf("volume config did not round-trip (and tink's own and Incus's keys must stay out): %v", got)
	}
	if !res.Verified {
		t.Errorf("must plan as no changes: %+v", res.Plans)
	}
}

// Found live exporting a --user 1000:1000 instance: the image names no user, so the group was never compared, and oci.gid was dropped.
func TestAGroupAPersonSetIsKeptWhenTheImageNamesNone(t *testing.T) {
	rt := ociRuntime{Entrypoint: []string{"/app/x"}, WorkingDir: "/app"} // no User
	base := map[string]string{"oci.entrypoint": "/app/x", "oci.cwd": "/app", "oci.uid": "1000"}

	cfg := copyMap(base)
	cfg["oci.gid"] = "1000"
	got := imageDerivedKeys(cfg, rt)
	if got["oci.gid"] {
		t.Error("oci.gid=1000 was set by --user and the image says nothing about a group: it must be kept")
	}
	if got["oci.uid"] {
		t.Error("oci.uid=1000 differs from the image's root and must be kept")
	}

	cfg["oci.gid"] = "0"
	if !imageDerivedKeys(cfg, rt)["oci.gid"] {
		t.Error("the root group is what an image with no user has")
	}
	delete(cfg, "oci.gid")
	if !imageDerivedKeys(cfg, rt)["oci.gid"] {
		t.Error("no oci.gid at all is nothing to write")
	}

	// an image that names the group: equal to it is its own, anything else is an override
	named := ociRuntime{Entrypoint: []string{"/app/x"}, WorkingDir: "/app", User: "1000:1001"}
	cfg = map[string]string{"oci.entrypoint": "/app/x", "oci.cwd": "/app", "oci.uid": "1000", "oci.gid": "1001"}
	if !imageDerivedKeys(cfg, named)["oci.gid"] {
		t.Error("the image's own group is not an override")
	}
	cfg["oci.gid"] = "5"
	if imageDerivedKeys(cfg, named)["oci.gid"] {
		t.Error("a different group is an override")
	}
}

func TestAnEphemeralInstanceKeepsItsFlagThroughExport(t *testing.T) {
	inst := kumaInstance()
	inst.Ephemeral = true
	res, err := Export(&exportServer{inst: inst, volCfg: map[string]string{}}, ExportOptions{Project: "tink-play", Instances: []string{"kuma-play"}, Offline: true})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.YAML, "\nephemeral: true\n") {
		t.Errorf("export dropped ephemeral:\n%s", res.YAML)
	}
	path := t.TempDir() + "/tink.yaml"
	if err := writeFile(path, res.YAML); err != nil {
		t.Fatal(err)
	}
	rs, err := LoadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !rs[2].Ephemeral {
		t.Errorf("ephemeral did not load: %+v", rs[2])
	}
	if !res.Verified {
		t.Errorf("must plan as no changes: %+v", res.Plans)
	}
	// and a plain instance does not grow the line
	plain, _ := Export(&exportServer{inst: kumaInstance(), volCfg: map[string]string{}}, ExportOptions{Project: "tink-play", Instances: []string{"kuma-play"}, Offline: true})
	if strings.Contains(plain.YAML, "ephemeral") {
		t.Errorf("a persistent instance says nothing about it:\n%s", plain.YAML)
	}
}

func TestPlanSeesAnInstanceThatShouldBeEphemeralAndIsNot(t *testing.T) {
	s := &exportServer{inst: kumaInstance(), volCfg: map[string]string{}} // not ephemeral
	plans, err := PlanWithOptions(s, []Resource{{Kind: KindInstance, Name: "kuma-play", Ephemeral: true}}, PlanOptions{Offline: true})
	if err != nil {
		t.Fatal(err)
	}
	if plans[0].Action != ActionUpdate || !strings.Contains(strings.Join(plans[0].Changes, "\n"), "ephemeral: false -> true") {
		t.Errorf("%+v", plans[0])
	}
	// not declaring it changes nothing, as with every other field
	plans, _ = PlanWithOptions(s, []Resource{{Kind: KindInstance, Name: "kuma-play"}}, PlanOptions{Offline: true})
	if plans[0].Action != ActionNone {
		t.Errorf("%+v", plans[0])
	}
}

func TestEphemeralIsOnlyForInstances(t *testing.T) {
	if err := Validate(Resource{Kind: KindStorageVolume, Name: "x", Ephemeral: true}); err == nil {
		t.Error("a volume cannot be ephemeral")
	}
	if err := Validate(Resource{Kind: KindInstance, Name: "x", Image: "docker-oci:alpine:3", Ephemeral: true}); err != nil {
		t.Errorf("an instance can: %v", err)
	}
}

// What tink wrote on an instance as state is not something a person declared, so an exported stack must not carry it: a stack that declared such a
// key would be applying a record of what happened on this host as if it were a setting. Any other key under user.tink.* is a person's, and stays. The run command is the one record that is written, as a comment, because it says how the instance
// was made.
func TestExportWritesNoKeyTinkWroteAsState(t *testing.T) {
	inst := kumaInstance()
	state := []string{
		triggerHashConfigKey("reload-proxy"),    // what a kind: exec with triggers stores to know it already ran
		helper.MarkerKey,                        // the helper's marker
		helper.StatusKey,                        // its status document
		helper.StatusVolumeKey,                  // the pointer to the volume that holds the status document
		helper.MarkerKey + ".pool",              // where it was installed
		helper.MarkerKey + ".remote",            // the remote it reaches the host's API by
		helper.MarkerKey + ".image",             // the image it runs
		helper.MarkerKey + ".image-fingerprint", // the fingerprint of that image
		ownership.IntentPrefix + "publish.web",  // a stamp of a feature that has been removed: intent like any other, so dropped
		ownership.Key,                           //
		instance.KeyCommand,                     // written to a comment, not to config
	}
	for _, k := range state {
		inst.Config[k] = "x"
	}
	facts := map[string]string{
		"user.tink.note":      "the proxy",
		"user.tink.note.eth0": "the LAN side",
		"user.purpose":        "ingress",
	}
	for k, v := range facts {
		inst.Config[k] = v
	}

	s := &exportServer{inst: inst, volCfg: map[string]string{}}
	res, err := Export(s, ExportOptions{Project: "tink-play", Instances: []string{"kuma-play"}, Offline: true})
	if err != nil {
		t.Fatal(err)
	}
	rs := loadExported(t, res.YAML)
	var got Resource
	for _, r := range rs {
		if r.Kind == KindInstance {
			got = r
		}
	}
	for k := range got.Config {
		if !strings.HasPrefix(k, "user.tink.") {
			continue
		}
		if _, isFact := facts[k]; !isFact {
			t.Errorf("the exported instance declares %s, which tink wrote as state:\n%s", k, res.YAML)
		}
	}
	for k, v := range facts {
		if got.Config[k] != v {
			t.Errorf("a fact a person set is kept: %s = %q, want %q\n%s", k, got.Config[k], v, res.YAML)
		}
	}
}

// loadExported reads exported YAML back the way a person's stack would be read.
func loadExported(t *testing.T, y string) []Resource {
	t.Helper()
	path := t.TempDir() + "/tink.yaml"
	if err := writeFile(path, y); err != nil {
		t.Fatal(err)
	}
	rs, err := LoadFile(path)
	if err != nil {
		t.Fatalf("tink must be able to read what tink export wrote: %v\n%s", err, y)
	}
	return rs
}

// `tink run` writes the file of one app: a stack of its own, named for it, without the project's document (run never makes a project, and a project's
// config is somebody else's to declare), and under a header that says what the file is.
func TestExportForAStackOfItsOwn(t *testing.T) {
	s := &exportServer{inst: kumaInstance(), volCfg: map[string]string{}}
	res, err := Export(s, ExportOptions{Project: "tink-play", Instances: []string{"kuma-play"}, Offline: true,
		Stack: "kuma-play", NoProject: true, Header: []string{"Written by a test."}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(res.YAML, "# Written by a test.\nkind: stack\nname: kuma-play\n---\n") {
		t.Errorf("the file starts with its header and the stack document:\n%s", res.YAML)
	}
	if strings.Contains(res.YAML, "kind: project") || strings.Contains(res.YAML, "Exported by `tink export`") {
		t.Errorf("no project document and not export's header:\n%s", res.YAML)
	}
	path := t.TempDir() + "/kuma-play.yaml"
	if err := writeFile(path, res.YAML); err != nil {
		t.Fatal(err)
	}
	rs, err := LoadFile(path)
	if err != nil {
		t.Fatalf("the file must load: %v\n%s", err, res.YAML)
	}
	if name, err := StackName(rs); err != nil || name != "kuma-play" {
		t.Errorf("stack name = %q, %v", name, err)
	}
	for _, r := range rs {
		if (r.Kind == KindInstance || r.Kind == KindStorageVolume) && r.Project != "tink-play" {
			t.Errorf("%s/%s lost its project: %q", r.Kind, r.Name, r.Project)
		}
	}
	if !res.Verified {
		t.Errorf("it must plan as no changes: %+v", res.Plans)
	}
}

// The values behind the ${secret:NAME} references are handed to the caller by name, so that it can apply the file it has just written without a store.
// They are in no text the result holds.
func TestExportHandsBackTheSecretValuesItLeftOut(t *testing.T) {
	s := &exportServer{inst: kumaInstance(), volCfg: map[string]string{}}
	res, err := Export(s, ExportOptions{Project: "tink-play", Instances: []string{"kuma-play"}, Offline: true})
	if err != nil {
		t.Fatal(err)
	}
	if got := res.Secrets["kuma-play-db_password"]; got != "hunter2" || len(res.Secrets) != 1 {
		t.Errorf("Secrets = %v, want the one value under the name the file refers to", res.Secrets)
	}
	if strings.Contains(res.YAML+strings.Join(res.Notes, "\n"), "hunter2") {
		t.Error("the value is in the text")
	}
}
