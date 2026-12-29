package gateway

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/hfeixas/inferyard/internal/agent"
)

// Alias is a name of yours for whichever model should answer to it.
type Alias struct {
	// Name is what clients ask for. It may end in * to answer for every name that starts so ("claude-*").
	Name string `json:"name"`
	// Targets are models, best first: the first one that can answer does.
	Targets []string `json:"targets"`
	// Spill sends a request to the next target when every slot of the first is taken, rather than wait.
	Spill bool `json:"spill,omitempty"`
	// Before is the model that was first before the one that is now, to go back to.
	Before string `json:"before,omitempty"`
	// Trial is another model that takes a share of the conversations, to see how it does.
	Trial *Trial `json:"trial,omitempty"`
}

// Key lets a client in. Only its hash is kept.
type Key struct {
	ID      string    `json:"id"`
	Name    string    `json:"name"`
	Hash    string    `json:"hash,omitempty"`
	Hint    string    `json:"hint"`
	Keyless bool      `json:"keyless,omitempty"`
	Created time.Time `json:"created"`
	Used    time.Time `json:"used,omitzero"`
	Limits
}

// AutoOrder is the models or machines chosen for each kind of work, in the order they should be tried.
// Older state stored one model per kind; UnmarshalJSON accepts both forms.
type AutoOrder map[string][]string

func (a *AutoOrder) UnmarshalJSON(data []byte) error {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	out := AutoOrder{}
	for kind, v := range raw {
		var many []string
		if err := json.Unmarshal(v, &many); err != nil {
			var one string
			if err := json.Unmarshal(v, &one); err != nil {
				return err
			}
			many = []string{one}
		}
		if many = cleanTargets(many); len(many) > 0 && slices.Contains(Kinds, kind) {
			out[kind] = many
		}
	}
	*a = out
	return nil
}

// cleanTargets keeps the order while dropping blank and repeated choices.
func cleanTargets(targets []string) []string {
	out, seen := make([]string, 0, len(targets)), map[string]bool{}
	for _, target := range targets {
		target = strings.TrimSpace(target)
		if target == "" || seen[strings.ToLower(target)] {
			continue
		}
		seen[strings.ToLower(target)] = true
		out = append(out, target)
	}
	return out
}

type state struct {
	Admin string `json:"admin"` // hash of the admin's key
	Join  string `json:"join"`  // hash of the key machines join with
	Keys  []Key  `json:"keys"`
	// Machines are those that have joined, each with a key of its own.
	Machines []Machine       `json:"machines,omitempty"`
	Aliases  []Alias         `json:"aliases"`
	Shared   map[string]bool `json:"shared"` // machine:port, where it differs from the default
	// Auto is what the user chose for a kind of work, where the gateway shouldn't choose itself.
	Auto AutoOrder `json:"auto,omitempty"`
	// Limits are those of everything together, of each key without its own, and of machines and models, by scope.
	Limits map[string]Rule `json:"limits,omitempty"`
	// Prices are what models cost at clouds, by their names in small letters.
	Prices       map[string]Priced `json:"prices,omitempty"`
	Capabilities overrides         `json:"capabilities,omitempty"`
	// Tell is who hears when a name can't be answered.
	Tell Tell `json:"tell,omitzero"`
	// Sessions are the browsers signed in to the page.
	Sessions []Session `json:"sessions,omitempty"`
}

// Store keeps the gateway's settings in one file.
type Store struct {
	mu         sync.RWMutex
	path       string
	s          state
	dirty      bool
	touchTimer *time.Timer
}

func hash(key string) string { h := sha256.Sum256([]byte(key)); return hex.EncodeToString(h[:]) }

func newKey(prefix string) string {
	b := make([]byte, 24)
	rand.Read(b)
	return prefix + base64.RawURLEncoding.EncodeToString(b)
}

// Fresh is what a new gateway tells its owner, once.
type Fresh struct{ Admin, Join string }

// Open reads the settings in dir, or makes new ones.
func Open(dir string) (*Store, *Fresh, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, nil, err
	}
	st := &Store{path: filepath.Join(dir, "gateway.json")}
	data, err := os.ReadFile(st.path)
	if errors.Is(err, os.ErrNotExist) {
		fresh := &Fresh{newKey("iy_admin_"), newKey("iy_join_")}
		st.s = state{Admin: hash(fresh.Admin), Join: hash(fresh.Join), Shared: map[string]bool{}}
		return st, fresh, st.save()
	}
	if err != nil {
		return nil, nil, err
	}
	if err := json.Unmarshal(data, &st.s); err != nil {
		return nil, nil, err
	}
	if st.s.Shared == nil {
		st.s.Shared = map[string]bool{}
	}
	return st, nil, nil
}

func (st *Store) save() error {
	if st.touchTimer != nil {
		st.touchTimer.Stop()
		st.touchTimer = nil
	}
	st.dirty = false
	data, err := json.MarshalIndent(st.s, "", "  ")
	if err != nil {
		return err
	}
	return replace(st.path, data)
}

// Flush writes any pending key-usage timestamp update to disk immediately.
func (st *Store) Flush() error {
	st.mu.Lock()
	defer st.mu.Unlock()
	if !st.dirty {
		if st.touchTimer != nil {
			st.touchTimer.Stop()
			st.touchTimer = nil
		}
		return nil
	}
	return st.save()
}

// replace writes a file whole or not at all.
func replace(path string, data []byte) error {
	tmp := path + ".new"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func matches(key, hashed string) bool {
	return key != "" && hashed != "" && subtle.ConstantTimeCompare([]byte(hash(key)), []byte(hashed)) == 1
}

func (st *Store) IsAdmin(key string) bool {
	st.mu.RLock()
	defer st.mu.RUnlock()
	return matches(key, st.s.Admin)
}

// IsJoin says whether a machine may join with this key. The gateway's fingerprint may still be on it.
func (st *Store) IsJoin(key string) bool {
	key, _, _ = strings.Cut(key, ".")
	st.mu.RLock()
	defer st.mu.RUnlock()
	return matches(key, st.s.Join)
}

// NewJoin replaces the key machines join with. Those that have joined have their own, and stay.
func (st *Store) NewJoin() (string, error) {
	st.mu.Lock()
	defer st.mu.Unlock()
	key := newKey("iy_join_")
	st.s.Join = hash(key)
	return key, st.save()
}

// NewAdmin replaces the admin's key, and signs out every browser but the one with this session.
func (st *Store) NewAdmin(session string) (string, error) {
	st.mu.Lock()
	defer st.mu.Unlock()
	key := newKey("iy_admin_")
	st.s.Admin = hash(key)
	st.keepSession(session)
	return key, st.save()
}

// Machine is one that has joined, and what it last said of itself, so that it can be shown and removed while it is away.
type Machine struct {
	ID       string    `json:"id"`
	Hash     string    `json:"hash"`
	Joined   time.Time `json:"joined"`
	Name     string    `json:"name"`
	OS       string    `json:"os"`
	Arch     string    `json:"arch"`
	MemoryGB int       `json:"memoryGB,omitempty"`
	Version  string    `json:"version"`
}

var errTaken = errors.New("another machine has joined under this one's id. If this is that machine, remove it on the Machines page and join again")

// Join lets a machine in with a key of its own.
func (st *Store) Join(id, key string) error {
	if id == "" || strings.HasPrefix(id, accountID) || len(id) > 100 || len(key) < 40 || len(key) > 200 {
		return errors.New("that isn't a machine's id and key")
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	for _, m := range st.s.Machines {
		if m.ID == id {
			if matches(key, m.Hash) {
				return nil
			}
			return errTaken
		}
	}
	if len(st.s.Machines) >= 1000 {
		return errors.New("a gateway takes at most 1,000 machines")
	}
	st.s.Machines = append(st.s.Machines, Machine{ID: id, Hash: hash(key), Joined: time.Now().UTC(), Name: id})
	return st.save()
}

func (st *Store) IsMachine(id, key string) bool {
	st.mu.RLock()
	defer st.mu.RUnlock()
	return slices.ContainsFunc(st.s.Machines, func(m Machine) bool { return m.ID == id && matches(key, m.Hash) })
}

// DropMachine ends a machine's key. The join key it may still have ends too, or it would be back in a moment.
func (st *Store) DropMachine(id string) error {
	st.mu.Lock()
	defer st.mu.Unlock()
	had := len(st.s.Machines)
	if st.s.Machines = slices.DeleteFunc(st.s.Machines, func(m Machine) bool { return m.ID == id }); len(st.s.Machines) == had {
		return errors.New("that machine is gone already")
	}
	st.s.Join = ""
	delete(st.s.Limits, machineScope(id))
	st.forgetCapabilities(id)
	return st.save()
}

// dropAccount forgets what was set for a cloud that is removed.
func (st *Store) dropAccount(id string) error {
	st.mu.Lock()
	defer st.mu.Unlock()
	delete(st.s.Limits, machineScope(id))
	delete(st.s.Shared, place(id, accountPort))
	st.forgetCapabilities(id)
	return st.save()
}

// Describe keeps what a machine says of itself, when that has changed.
func (st *Store) Describe(r agent.Report) {
	st.mu.Lock()
	defer st.mu.Unlock()
	for i := range st.s.Machines {
		if m := &st.s.Machines[i]; m.ID == r.ID {
			now := *m
			now.Name, now.OS, now.Arch, now.MemoryGB, now.Version = r.Name, r.OS, r.Arch, r.MemoryGB, r.Version
			if now != *m {
				*m = now
				st.save()
			}
			return
		}
	}
}

func (st *Store) Machines() []Machine {
	st.mu.RLock()
	defer st.mu.RUnlock()
	return slices.Clone(st.s.Machines)
}

// knows says whether a key is any of ours.
func (st *Store) knows(key string) bool {
	if st.IsAdmin(key) || st.IsJoin(key) || st.IsSession(key) {
		return true
	}
	st.mu.RLock()
	defer st.mu.RUnlock()
	return slices.ContainsFunc(st.s.Keys, func(k Key) bool { return matches(key, k.Hash) }) || slices.ContainsFunc(st.s.Machines, func(m Machine) bool { return matches(key, m.Hash) })
}

// Client is the key a request came with, if it is one of ours. A keyless client
// answers requests that carry no key or the no-key placeholder; a wrong key is still wrong.
func (st *Store) Client(key string) (Key, bool) {
	keyless := key == "" || key == "no-key"
	var hb []byte
	if !keyless {
		hb = []byte(hash(key))
	}
	now := time.Now()
	st.mu.RLock()
	matched, id, stale := -1, "", false
	for i := range st.s.Keys {
		k := &st.s.Keys[i]
		ok := false
		if keyless {
			ok = k.Keyless
		} else if len(k.Hash) == len(hb) {
			ok = subtle.ConstantTimeCompare(hb, []byte(k.Hash)) == 1
		}
		if ok && matched < 0 {
			matched, id, stale = i, k.ID, now.Sub(k.Used) > time.Minute
			if keyless {
				break
			}
		}
	}
	if matched < 0 {
		st.mu.RUnlock()
		return Key{}, false
	}
	if !stale {
		out := st.s.Keys[matched]
		st.mu.RUnlock()
		return out, true
	}
	st.mu.RUnlock()

	st.mu.Lock()
	defer st.mu.Unlock()
	for i := range st.s.Keys {
		if st.s.Keys[i].ID == id {
			st.touch(&st.s.Keys[i], now)
			return st.s.Keys[i], true
		}
	}
	return Key{}, false
}

func (st *Store) touch(k *Key, now time.Time) {
	if now.Sub(k.Used) <= time.Minute {
		return
	}
	k.Used = now.UTC()
	st.dirty = true
	if st.touchTimer == nil {
		st.touchTimer = time.AfterFunc(2*time.Second, func() { _ = st.Flush() })
	}
}

func keyName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || len(name) > 60 {
		return "", errors.New("give the client a name of up to 60 characters")
	}
	return name, nil
}

func (st *Store) AddKey(name string, l Limits) (Key, string, error) {
	name, err := keyName(name)
	if err == nil {
		err = l.tidy(none)
	}
	if err != nil {
		return Key{}, "", err
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	secret := newKey("iy_")
	k := Key{ID: newKey("")[:10], Name: name, Hash: hash(secret), Hint: secret[len(secret)-4:], Created: time.Now().UTC(), Limits: l}
	st.s.Keys = append(st.s.Keys, k)
	return k, secret, st.save()
}

// AddKeyless adds the one client that answers requests carrying no key. A
// second would make it unclear whose use a keyless request is, so it is refused.
func (st *Store) AddKeyless(name string, l Limits) (Key, error) {
	name, err := keyName(name)
	if err == nil {
		err = l.tidy(none)
	}
	if err != nil {
		return Key{}, err
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	if slices.ContainsFunc(st.s.Keys, func(k Key) bool { return k.Keyless }) {
		return Key{}, errors.New("a keyless client already exists; remove it first")
	}
	k := Key{ID: newKey("")[:10], Name: name, Hint: "no key", Keyless: true, Created: time.Now().UTC(), Limits: l}
	st.s.Keys = append(st.s.Keys, k)
	return k, st.save()
}

// SetKey gives a key another name and other limits. They hold from its next request.
func (st *Store) SetKey(id, name string, l Limits) error {
	name, err := keyName(name)
	if err == nil {
		err = l.tidy(none)
	}
	if err != nil {
		return err
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	i := slices.IndexFunc(st.s.Keys, func(k Key) bool { return k.ID == id })
	if i < 0 {
		return errors.New("that key is gone")
	}
	st.s.Keys[i].Name, st.s.Keys[i].Limits = name, l
	return st.save()
}

// Limits are those of everything that isn't a key.
func (st *Store) Limits() map[string]Rule {
	st.mu.RLock()
	defer st.mu.RUnlock()
	return maps.Clone(st.s.Limits)
}

// SetLimits holds everything together, each key, a machine or a model to limits. Empty ones take them away.
func (st *Store) SetLimits(id string, r Rule) error {
	kind, name, _ := strings.Cut(id, " ")
	one := kind == "machine" || kind == "model"
	switch {
	case (one && name == "") || (!one && id != everything && id != eachKey):
		return errors.New("say what the limits are for")
	case len(r.Models) > 0 || !r.Until.IsZero():
		return errors.New("only a key can be limited to some models, or to a last day")
	case one && r.Cloud != nil:
		return errors.New("a limit for all clouds goes on a key, or on everything")
	case kind == "machine" && (r.Money != 0 || r.Month != 0):
		return errors.New("a limit in dollars goes on a key, on a model at a cloud, or on everything")
	}
	if err := r.tidy(0); err != nil {
		return err
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.s.Limits == nil {
		st.s.Limits = map[string]Rule{}
	}
	if st.s.Limits[id] = r; r.empty() {
		delete(st.s.Limits, id)
	}
	return st.save()
}

func (st *Store) DropKey(id string) error {
	st.mu.Lock()
	defer st.mu.Unlock()
	st.s.Keys = slices.DeleteFunc(st.s.Keys, func(k Key) bool { return k.ID == id })
	return st.save()
}

func (st *Store) Keys() []Key {
	st.mu.RLock()
	defer st.mu.RUnlock()
	out := slices.Clone(st.s.Keys)
	for i := range out {
		out[i].Hash = ""
	}
	return out
}

func (st *Store) Aliases() []Alias {
	st.mu.RLock()
	defer st.mu.RUnlock()
	return slices.Clone(st.s.Aliases)
}

var aliasName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/-]{0,79}\*?$`)

func (st *Store) SetAlias(a Alias) error {
	if !aliasName.MatchString(a.Name) {
		return errors.New("a name is letters, digits and . _ : / -, and may end in *")
	}
	if _, is := autoKind(a.Name); is {
		return errors.New("auto is taken: it picks a model for each request")
	}
	a.Targets = slices.DeleteFunc(a.Targets, func(t string) bool { return strings.TrimSpace(t) == "" || t == a.Name })
	if len(a.Targets) == 0 {
		return errors.New("choose at least one model for it")
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	a.Before, a.Trial = "", nil
	if i := slices.IndexFunc(st.s.Aliases, func(x Alias) bool { return x.Name == a.Name }); i >= 0 {
		if was := st.s.Aliases[i]; strings.EqualFold(was.Targets[0], a.Targets[0]) {
			a.Before, a.Trial = was.Before, was.Trial // another first model ends a trial: there is nothing left to compare with
		} else {
			a.Before = was.Targets[0]
		}
		st.s.Aliases[i] = a
	} else {
		st.s.Aliases = append(st.s.Aliases, a)
	}
	return st.save()
}

// Auto is what the user chose for each kind of work, in order.
func (st *Store) Auto() map[string][]string {
	st.mu.RLock()
	defer st.mu.RUnlock()
	out := make(map[string][]string, len(st.s.Auto))
	for kind, targets := range st.s.Auto {
		out[kind] = slices.Clone(targets)
	}
	return out
}

// SetAuto chooses the machines or models for a kind of work, in order; none leaves it to the gateway.
func (st *Store) SetAuto(kind string, targets ...string) error {
	if !slices.Contains(Kinds, kind) {
		return errors.New("there is no such kind of work")
	}
	targets = cleanTargets(targets)
	st.mu.Lock()
	defer st.mu.Unlock()
	if len(targets) == 0 {
		delete(st.s.Auto, kind)
	} else {
		if st.s.Auto == nil {
			st.s.Auto = AutoOrder{}
		}
		st.s.Auto[kind] = slices.Clone(targets)
	}
	return st.save()
}

func (st *Store) DropAlias(name string) error {
	st.mu.Lock()
	defer st.mu.Unlock()
	st.s.Aliases = slices.DeleteFunc(st.s.Aliases, func(a Alias) bool { return a.Name == name })
	return st.save()
}

func (st *Store) Tell() Tell {
	st.mu.RLock()
	defer st.mu.RUnlock()
	return st.s.Tell
}

func (st *Store) SetTell(t Tell) error {
	st.mu.Lock()
	defer st.mu.Unlock()
	st.s.Tell = t
	return st.save()
}

// joined says whether a machine is still one of ours.
func (st *Store) joined(id string) bool {
	st.mu.RLock()
	defer st.mu.RUnlock()
	return slices.ContainsFunc(st.s.Machines, func(m Machine) bool { return m.ID == id })
}

func (st *Store) shared(at string, byDefault bool) bool {
	st.mu.RLock()
	defer st.mu.RUnlock()
	if on, said := st.s.Shared[at]; said {
		return on
	}
	return byDefault
}

func (st *Store) Share(at string, on bool) error {
	st.mu.Lock()
	defer st.mu.Unlock()
	st.s.Shared[at] = on
	return st.save()
}
