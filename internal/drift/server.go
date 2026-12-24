package drift

import (
	"fmt"
	"strings"

	incus "github.com/lxc/incus/v7/client"
	"github.com/lxc/incus/v7/shared/api"

	"github.com/minihci/tink/internal/incusapi"
)

// Server is everything a pass asks of Incus: the lists it reads, the one object it reads again when it writes, the write, and the start of an
// instance. There is no call here that deletes or stops anything, and none that creates: the daemon's certificate holds an edit right on the objects a
// stack owns, which in Incus includes delete, and what keeps it from deleting is that this package cannot ask (TestThePackageCannotDelete).
type Server interface {
	// The lists, across every project.
	Instances() ([]api.Instance, error)
	Profiles() ([]api.Profile, error)
	Volumes() ([]Volume, error) // the custom volumes of every pool
	Networks() ([]api.Network, error)
	NetworkACLs() ([]api.NetworkACL, error)
	// LiveUpdatable answers which instance keys take effect on a running instance, from the server's configuration metadata.
	LiveUpdatable() (LiveUpdatable, error)

	// One object as it is now.
	Instance(project, name string) (*api.Instance, error)
	Profile(project, name string) (*api.Profile, error)
	Volume(project, pool, name string) (*api.StorageVolume, error)
	Network(name string) (*api.Network, error)
	NetworkACL(name string) (*api.NetworkACL, error)

	// The writes. Each reads the object, asks change what to write in its place and writes that with the ETag of the read, so the server refuses it
	// when the object changed in between; the read, the question and the write are then done again. change answers false to write nothing.
	ChangeInstance(project, name string, change func(api.Instance) (api.InstancePut, bool)) error
	ChangeProfile(project, name string, change func(api.Profile) (api.ProfilePut, bool)) error
	ChangeVolume(project, pool, name string, change func(api.StorageVolume) (api.StorageVolumePut, bool)) error
	ChangeNetwork(name string, change func(api.Network) (api.NetworkPut, bool)) error
	ChangeNetworkACL(name string, change func(api.NetworkACL) (api.NetworkACLPut, bool)) error

	// StartInstance starts a stopped instance and waits for the start.
	StartInstance(project, name string) error
}

// Volume is a custom storage volume with the pool it is in, which a listing of one pool does not repeat on each volume.
type Volume struct {
	Pool string
	api.StorageVolume
}

// Incus is Server on a real connection. Connect opens one for each call that needs it, as the rest of the daemon does, so a daemon that outlives a
// restart of Incus carries on without being restarted.
type Incus struct {
	Connect func() (incus.InstanceServer, error)
}

var _ Server = Incus{}

func (s Incus) in(project string) (incus.InstanceServer, error) {
	c, err := s.Connect()
	if err != nil {
		return nil, err
	}
	if project != "" {
		c = c.UseProject(project)
	}
	return c, nil
}

func (s Incus) Instances() ([]api.Instance, error) {
	c, err := s.in("")
	if err != nil {
		return nil, err
	}
	return c.GetInstancesAllProjects(api.InstanceTypeAny)
}

func (s Incus) Profiles() ([]api.Profile, error) {
	c, err := s.in("")
	if err != nil {
		return nil, err
	}
	return c.GetProfilesAllProjects()
}

func (s Incus) Volumes() ([]Volume, error) {
	c, err := s.in("")
	if err != nil {
		return nil, err
	}
	pools, err := c.GetStoragePoolNames()
	if err != nil {
		return nil, err
	}
	var out []Volume
	for _, pool := range pools {
		vols, err := c.GetStoragePoolVolumesAllProjects(pool)
		if err != nil {
			return nil, fmt.Errorf("pool %s: %w", pool, err)
		}
		for _, v := range vols {
			if v.Type == "custom" {
				out = append(out, Volume{Pool: pool, StorageVolume: v})
			}
		}
	}
	return out, nil
}

func (s Incus) Networks() ([]api.Network, error) {
	c, err := s.in("")
	if err != nil {
		return nil, err
	}
	return c.GetNetworks()
}

func (s Incus) NetworkACLs() ([]api.NetworkACL, error) {
	c, err := s.in("")
	if err != nil {
		return nil, err
	}
	return c.GetNetworkACLs()
}

// LiveUpdatable reads the configuration metadata once and answers from it. A key is live when the server says "yes", or "yes (containers only)" for a
// container; a key the metadata lists as a pattern ("environment.*") covers every key under it; a key the metadata does not know is not live, so it is
// put back only while the instance is stopped.
func (s Incus) LiveUpdatable() (LiveUpdatable, error) {
	c, err := s.in("")
	if err != nil {
		return nil, err
	}
	meta, err := c.GetMetadataConfiguration()
	if err != nil {
		return nil, err
	}
	return liveFromMetadata(meta), nil
}

func liveFromMetadata(meta *api.MetadataConfiguration) LiveUpdatable {
	type answer struct{ always, containers bool }
	exact := map[string]answer{}
	prefix := map[string]answer{}
	for _, group := range meta.Config["instance"] {
		for _, keys := range group.Keys {
			for name, key := range keys {
				live := strings.ToLower(key.LiveUpdate)
				a := answer{always: live == "yes", containers: strings.HasPrefix(live, "yes")}
				if p, ok := strings.CutSuffix(name, "*"); ok {
					prefix[p] = a
					continue
				}
				exact[name] = a
			}
		}
	}
	return func(key string, container bool) bool {
		a, ok := exact[key]
		if !ok {
			best := -1
			for p, pa := range prefix {
				if strings.HasPrefix(key, p) && len(p) > best {
					a, ok, best = pa, true, len(p)
				}
			}
		}
		if !ok {
			return false
		}
		return a.always || a.containers && container
	}
}

func (s Incus) Instance(project, name string) (*api.Instance, error) {
	c, err := s.in(project)
	if err != nil {
		return nil, err
	}
	inst, _, err := c.GetInstance(name)
	return inst, err
}

func (s Incus) ChangeInstance(project, name string, change func(api.Instance) (api.InstancePut, bool)) error {
	c, err := s.in(project)
	if err != nil {
		return err
	}
	return incusapi.RetryOnConflict(func() error {
		inst, etag, err := c.GetInstance(name)
		if err != nil {
			return err
		}
		put, ok := change(*inst)
		if !ok {
			return nil
		}
		op, err := c.UpdateInstance(name, put, etag)
		if err != nil {
			return err
		}
		return op.Wait()
	})
}

func (s Incus) Profile(project, name string) (*api.Profile, error) {
	c, err := s.in(project)
	if err != nil {
		return nil, err
	}
	p, _, err := c.GetProfile(name)
	return p, err
}

func (s Incus) ChangeProfile(project, name string, change func(api.Profile) (api.ProfilePut, bool)) error {
	c, err := s.in(project)
	if err != nil {
		return err
	}
	return incusapi.RetryOnConflict(func() error {
		p, etag, err := c.GetProfile(name)
		if err != nil {
			return err
		}
		put, ok := change(*p)
		if !ok {
			return nil
		}
		return c.UpdateProfile(name, put, etag)
	})
}

func (s Incus) Volume(project, pool, name string) (*api.StorageVolume, error) {
	c, err := s.in(project)
	if err != nil {
		return nil, err
	}
	v, _, err := c.GetStoragePoolVolume(pool, "custom", name)
	return v, err
}

func (s Incus) ChangeVolume(project, pool, name string, change func(api.StorageVolume) (api.StorageVolumePut, bool)) error {
	c, err := s.in(project)
	if err != nil {
		return err
	}
	return incusapi.RetryOnConflict(func() error {
		v, etag, err := c.GetStoragePoolVolume(pool, "custom", name)
		if err != nil {
			return err
		}
		put, ok := change(*v)
		if !ok {
			return nil
		}
		return c.UpdateStoragePoolVolume(pool, "custom", name, put, etag)
	})
}

func (s Incus) Network(name string) (*api.Network, error) {
	c, err := s.in("")
	if err != nil {
		return nil, err
	}
	n, _, err := c.GetNetwork(name)
	return n, err
}

func (s Incus) ChangeNetwork(name string, change func(api.Network) (api.NetworkPut, bool)) error {
	c, err := s.in("")
	if err != nil {
		return err
	}
	return incusapi.RetryOnConflict(func() error {
		n, etag, err := c.GetNetwork(name)
		if err != nil {
			return err
		}
		put, ok := change(*n)
		if !ok {
			return nil
		}
		return c.UpdateNetwork(name, put, etag)
	})
}

func (s Incus) NetworkACL(name string) (*api.NetworkACL, error) {
	c, err := s.in("")
	if err != nil {
		return nil, err
	}
	a, _, err := c.GetNetworkACL(name)
	return a, err
}

func (s Incus) ChangeNetworkACL(name string, change func(api.NetworkACL) (api.NetworkACLPut, bool)) error {
	c, err := s.in("")
	if err != nil {
		return err
	}
	return incusapi.RetryOnConflict(func() error {
		a, etag, err := c.GetNetworkACL(name)
		if err != nil {
			return err
		}
		put, ok := change(*a)
		if !ok {
			return nil
		}
		return c.UpdateNetworkACL(name, put, etag)
	})
}

func (s Incus) StartInstance(project, name string) error {
	c, err := s.in(project)
	if err != nil {
		return err
	}
	op, err := c.UpdateInstanceState(name, api.InstanceStatePut{Action: "start", Timeout: 30}, "")
	if err != nil {
		return err
	}
	return op.Wait()
}
