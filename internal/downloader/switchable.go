package downloader

import (
	"context"
	"sync/atomic"
)

// Switchable is the one download client the rest of ArrGo holds. Settings
// swaps the client behind it, so edits apply without a restart. With no client
// every call fails as ErrKindUnavailable, the same as an unreachable client,
// so nothing ever reads "not configured" as "absent".
//
// It also applies the remote path mappings, so every consumer sees and passes
// ArrGo-local paths only.
type Switchable struct {
	current atomic.Pointer[switchState]
}

// switchState is swapped as one value so a reader never pairs one client with
// another client's host or mappings.
type switchState struct {
	client   Client
	host     string
	mappings []PathMapping
}

func NewSwitchable() *Switchable { return &Switchable{} }

// Set replaces the live client, its URL and its path mappings; a nil client
// disconnects.
func (s *Switchable) Set(client Client, host string, mappings []PathMapping) {
	if client == nil {
		s.current.Store(nil)
		return
	}
	s.current.Store(&switchState{client: client, host: host, mappings: append([]PathMapping(nil), mappings...)})
}

func (s *Switchable) Configured() bool { return s.current.Load() != nil }

func (s *Switchable) state(op string) (*switchState, error) {
	if st := s.current.Load(); st != nil {
		return st, nil
	}
	return nil, &Error{Kind: ErrKindUnavailable, Op: op, Msg: "No download client is connected; add one under Settings > Connections"}
}

func (s *Switchable) Name() string {
	if st := s.current.Load(); st != nil {
		return st.client.Name()
	}
	return "Download client"
}

func (s *Switchable) Capabilities() Capabilities {
	if st := s.current.Load(); st != nil {
		return st.client.Capabilities()
	}
	return Capabilities{}
}

func (st *switchState) toLocal(t *Torrent) {
	t.SavePath = MapToLocal(st.mappings, st.host, t.SavePath)
	t.ContentPath = MapToLocal(st.mappings, st.host, t.ContentPath)
}

func (s *Switchable) Probe(ctx context.Context) error {
	st, err := s.state("probe")
	if err != nil {
		return err
	}
	return st.client.Probe(ctx)
}

func (s *Switchable) Add(ctx context.Context, magnet string, opts AddOptions) error {
	st, err := s.state("add")
	if err != nil {
		return err
	}
	opts.SavePath = MapToRemote(st.mappings, st.host, opts.SavePath)
	return st.client.Add(ctx, magnet, opts)
}

func (s *Switchable) Inspect(ctx context.Context, hash string) (*Torrent, error) {
	st, err := s.state("inspect")
	if err != nil {
		return nil, err
	}
	t, err := st.client.Inspect(ctx, hash)
	if err != nil || t == nil {
		return t, err
	}
	st.toLocal(t)
	return t, nil
}

func (s *Switchable) List(ctx context.Context, filter ListFilter) ([]Torrent, error) {
	st, err := s.state("list")
	if err != nil {
		return nil, err
	}
	list, err := st.client.List(ctx, filter)
	for i := range list {
		st.toLocal(&list[i])
	}
	return list, err
}

func (s *Switchable) GetFiles(ctx context.Context, hash string) ([]FileInfo, error) {
	st, err := s.state("files")
	if err != nil {
		return nil, err
	}
	return st.client.GetFiles(ctx, hash)
}

func (s *Switchable) Remove(ctx context.Context, hash string, opts RemoveOptions) error {
	st, err := s.state("remove")
	if err != nil {
		return err
	}
	return st.client.Remove(ctx, hash, opts)
}

func (s *Switchable) Pause(ctx context.Context, hashes ...string) error {
	st, err := s.state("pause")
	if err != nil {
		return err
	}
	return st.client.Pause(ctx, hashes...)
}

func (s *Switchable) Resume(ctx context.Context, hashes ...string) error {
	st, err := s.state("resume")
	if err != nil {
		return err
	}
	return st.client.Resume(ctx, hashes...)
}

func (s *Switchable) Recheck(ctx context.Context, hashes ...string) error {
	st, err := s.state("recheck")
	if err != nil {
		return err
	}
	return st.client.Recheck(ctx, hashes...)
}

func (s *Switchable) Reannounce(ctx context.Context, hashes ...string) error {
	st, err := s.state("reannounce")
	if err != nil {
		return err
	}
	return st.client.Reannounce(ctx, hashes...)
}

func (s *Switchable) SetQueuePriority(ctx context.Context, hash string, p QueuePriority) error {
	st, err := s.state("queue priority")
	if err != nil {
		return err
	}
	return st.client.SetQueuePriority(ctx, hash, p)
}

func (s *Switchable) SetFilePriority(ctx context.Context, hash string, indices []int, p FilePriority) error {
	st, err := s.state("file priority")
	if err != nil {
		return err
	}
	return st.client.SetFilePriority(ctx, hash, indices, p)
}

func (s *Switchable) Trackers(ctx context.Context, hash string) ([]TrackerStatus, error) {
	st, err := s.state("trackers")
	if err != nil {
		return nil, err
	}
	return st.client.Trackers(ctx, hash)
}

func (s *Switchable) SetTrackerList(ctx context.Context, urls []string) error {
	st, err := s.state("tracker list")
	if err != nil {
		return err
	}
	setter, ok := st.client.(interface {
		SetTrackerList(ctx context.Context, urls []string) error
	})
	if !ok {
		return &Error{Kind: ErrKindRejected, Op: "tracker list", Msg: st.client.Name() + " does not support tracker lists"}
	}
	return setter.SetTrackerList(ctx, urls)
}

// SavePaths returns the client's default download folder as the client sees
// it (remote) and as ArrGo sees it after path mappings (local).
func (s *Switchable) SavePaths(ctx context.Context) (remote, local string, err error) {
	st, err := s.state("save path")
	if err != nil {
		return "", "", err
	}
	reporter, ok := st.client.(SavePathReporter)
	if !ok {
		return "", "", &Error{Kind: ErrKindRejected, Op: "save path", Msg: st.client.Name() + " cannot report its download folder"}
	}
	remote, err = reporter.DefaultSavePath(ctx)
	if err != nil {
		return "", "", err
	}
	return remote, MapToLocal(st.mappings, st.host, remote), nil
}
