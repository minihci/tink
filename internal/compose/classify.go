package compose

// How each field of run.Options reaches the importer, or why it does not (#205).
//
// tink run and tink compose import share the translation (run.Build) but not the front door: the importer fills run.Options key by key from a compose
// service. A flag added to tink run therefore never reaches import unless someone remembers, which is how devices, privileged and a tmpfs came to
// be accepted by one and refused by the other. This table is the reminder that cannot be skipped: TestEveryRunOptionIsClassified walks run.Options
// by reflection and fails on a field that is not here, so adding a flag to tink run forces the decision in the same change.
//
// An entry is either the compose keys that fill the field (each must be a translated key in serviceKeys) or, in why, the reason import
// deliberately does not. Exactly one of the two is set.
type optionClass struct {
	keys []string
	why  string
}

var optionClasses = map[string]optionClass{
	"Name":        {keys: []string{"services"}}, // the service's name, with its underscores made hyphens
	"Image":       {keys: []string{"image"}},
	"Cmd":         {keys: []string{"entrypoint", "command"}},
	"Env":         {keys: []string{"environment"}},
	"EnvFile":     {keys: []string{"env_file"}},
	"Publish":     {keys: []string{"ports"}},
	"Volume":      {keys: []string{"volumes"}},
	"Restart":     {keys: []string{"restart"}},
	"User":        {keys: []string{"user"}},
	"Privileged":  {keys: []string{"privileged"}},
	"Device":      {keys: []string{"devices"}},
	"IncusDevice": {keys: []string{"tmpfs", "shm_size", "volumes"}}, // a tmpfs, which compose says in these keys (a volume of type tmpfs)
	"Pool":        {why: "the importer's own option (--pool), which is where managed volumes are made; not a compose key"},

	"Socket":      {why: "where tink run connects; import writes a file and connects to nothing"},
	"Project":     {why: "a decision for the person: the stack carries no project, the person names it where it is applied"},
	"Network":     {why: "a decision for the person: the instances join the network of the profile they use, and host networking is refused with the way out (run.HostNetworkAdvice)"},
	"IP":          {why: "a decision for the person: addresses come from the network the instance joins"},
	"Profiles":    {why: "a decision for the person: which profiles an instance layers belong to the server, not to the app"},
	"Rm":          {why: "run-only: an ephemeral instance is not something a stack keeps"},
	"VM":          {why: "compose has no key for a virtual machine; the person who wants one edits the stack"},
	"DryRun":      {why: "run-only: import never connects, and prints a file"},
	"Out":         {why: "run-only: progress lines for a command that creates"},
	"Stack":       {why: "run-only: the stack that tink run makes of the one instance it creates; import writes a stack file, and applying it is what stamps"},
	"Settle":      {why: "run-only: how long tink run waits after a start before it checks that the process is still running; import creates nothing"},
	"Memory":      {why: "not built: compose's mem_limit and deploy.resources.limits.memory have no file of the corpus using them yet; add the key when one does (the translation, run's -m, exists)"},
	"CPUs":        {why: "not built: compose's cpus and deploy.resources.limits.cpus have no file of the corpus using them yet; add the key when one does (the translation, run's --cpus, exists)"},
	"IncusConfig": {why: "the escape hatch for what no flag says; a compose file has no key for it, and the person edits the stack's config instead"},
}

// notOptions are the translated service keys that do not become a run.Options field: they are part of the instance document.
var notOptions = map[string]string{
	"depends_on": "the instance's depends_on: the start order",
}
