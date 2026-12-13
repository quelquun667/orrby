package addontest

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/addonshare"
)

// SyncSource is an in-memory addon.SyncSource (#68), for the tests of the
// caldav addon. Each person has a collection under the key of the kind
// ("events", "reminders"); AddCollection adds others ("e-<id>", "t-<id>",
// 1.9.0), which Share opens to other people at a level and Hide hides from
// them. It keeps each collection's items by name, counts revisions in one
// sequence per collection as the real sources do, and writes ETags and sync
// tokens in the contract's forms ("<gen>.<epoch>.<revision>" and
// urn:orrby:sync:<key>:<gen>.<epoch>:<seq>). Put and Delete refuse a person
// below Edit with need-privileges (caldav_read_only), and SetProps a name
// from anyone but the owner (addon.ErrSyncNameRefused). It reads only the UID line of
// a body; the codes of its refusals are its own (caldav_precondition_failed,
// caldav_uid_conflict, caldav_invalid, caldav_too_large). Fill the exported
// fields before use; it is safe for concurrent use.
type SyncSource struct {
	Kind addon.SyncKind
	// Generation ("" gives "00000000") and Epoch (0 gives 1) enter every
	// ETag and token.
	Generation string
	Epoch      int64
	// Err, when set, is returned by every method but SyncKind.
	Err error

	mu     sync.Mutex
	owners map[addon.UserID]*fakeCollection
	extra  map[string]*fakeCollection // by key
	calls  []string
}

type fakeCollection struct {
	key        string
	owner      addon.UserID
	ownerName  string
	seq, floor int64
	items      map[string]*fakeItem
	gone       map[string]int64
	props      addon.SyncCollection
	// The people it is shared with (1.9.0): their level, whether they hid
	// it, and the colour and order they chose.
	levels map[addon.UserID]addonshare.Level
	hidden map[addon.UserID]bool
	views  map[addon.UserID]addon.SyncProps
}

type fakeItem struct {
	uid        string
	data       []byte
	rev        int64
	modified   time.Time
	start, end time.Time
}

var _ addon.SyncSource = (*SyncSource)(nil)

// NewSyncSource returns an empty source of kind.
func NewSyncSource(kind addon.SyncKind) *SyncSource { return &SyncSource{Kind: kind} }

// Calls lists the methods called so far, in order.
func (s *SyncSource) Calls() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.calls)
}

// Seed writes an item as a device or the web would have, and returns its
// ETag. start and end are its span for Query's time-range; a zero start
// matches every range (an answer by excess).
func (s *SyncSource) Seed(owner addon.UserID, href, uid string, data []byte, start, end time.Time) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.col(owner)
	c.seq++
	c.items[href] = &fakeItem{uid: uid, data: slices.Clone(data), rev: c.seq, modified: time.Now().UTC(), start: start, end: end}
	delete(c.gone, href)
	return s.etag(c.seq)
}

// SetFloor makes every token of owner below seq invalid, as the purge of
// old deletions does; Seq is owner's current sequence.
func (s *SyncSource) SetFloor(owner addon.UserID, seq int64) {
	s.mu.Lock()
	s.col(owner).floor = seq
	s.mu.Unlock()
}

// Seq is owner's current sequence.
func (s *SyncSource) Seq(owner addon.UserID) int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.col(owner).seq
}

func (s *SyncSource) col(owner addon.UserID) *fakeCollection {
	if s.owners == nil {
		s.owners = map[addon.UserID]*fakeCollection{}
	}
	c := s.owners[owner]
	if c == nil {
		c = newFakeCollection(string(s.Kind), owner, "")
		s.owners[owner] = c
	}
	return c
}

func newFakeCollection(key string, owner addon.UserID, ownerName string) *fakeCollection {
	return &fakeCollection{key: key, owner: owner, ownerName: ownerName, items: map[string]*fakeItem{}, gone: map[string]int64{},
		levels: map[addon.UserID]addonshare.Level{}, hidden: map[addon.UserID]bool{}, views: map[addon.UserID]addon.SyncProps{}}
}

// AddCollection adds the collection key ("e-<id>", "t-<id>"), owned by
// owner, whose username is ownerName, and named name (1.9.0).
func (s *SyncSource) AddCollection(key string, owner addon.UserID, ownerName, name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.extra == nil {
		s.extra = map[string]*fakeCollection{}
	}
	c := newFakeCollection(key, owner, ownerName)
	c.props.Name = name
	s.extra[key] = c
}

// Share opens the collection key to person at level l (addonshare.None
// closes it).
func (s *SyncSource) Share(key string, person addon.UserID, l addonshare.Level) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.extra[key].levels[person] = l
}

// Hide hides the collection key from person, or shows it again.
func (s *SyncSource) Hide(key string, person addon.UserID, hidden bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.extra[key].hidden[person] = hidden
}

// SeedIn is Seed in the collection key that AddCollection added.
func (s *SyncSource) SeedIn(key, href, uid string, data []byte, start, end time.Time) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.extra[key]
	c.seq++
	c.items[href] = &fakeItem{uid: uid, data: slices.Clone(data), rev: c.seq, modified: time.Now().UTC(), start: start, end: end}
	delete(c.gone, href)
	return s.etag(c.seq)
}

// open is the collection key as person sees it, and person's level:
// addon.ErrSyncNotFound when person may not see it (no level, hidden when
// shared, unknown).
func (s *SyncSource) open(person addon.UserID, key string) (*fakeCollection, addonshare.Level, error) {
	if key == string(s.Kind) {
		return s.col(person), addonshare.Owner, nil
	}
	c := s.extra[key]
	switch {
	case c == nil:
		return nil, addonshare.None, addon.ErrSyncNotFound
	case c.owner == person:
		return c, addonshare.Owner, nil
	}
	l := c.levels[person]
	if l != addonshare.Read && l != addonshare.Edit || c.hidden[person] {
		return nil, addonshare.None, addon.ErrSyncNotFound
	}
	return c, l, nil
}

// readOnly is the refusal of a write below Edit.
func readOnly(privilege string) error {
	return &addon.SyncError{Status: 403, Code: "caldav_read_only", Element: "{DAV:}need-privileges", Privilege: privilege}
}

func (s *SyncSource) prefix() string {
	gen, epoch := s.Generation, s.Epoch
	if gen == "" {
		gen = "00000000"
	}
	if epoch == 0 {
		epoch = 1
	}
	return gen + "." + strconv.FormatInt(epoch, 10)
}

func (s *SyncSource) etag(rev int64) string {
	return `"` + s.prefix() + "." + strconv.FormatInt(rev, 10) + `"`
}

func (s *SyncSource) token(key string, seq int64) string {
	return fmt.Sprintf("urn:orrby:sync:%s:%s:%d", key, s.prefix(), seq)
}

// begin records the call and locks; the caller unlocks.
func (s *SyncSource) begin(name string) error {
	s.mu.Lock()
	s.calls = append(s.calls, name)
	return s.Err
}

func (s *SyncSource) item(href string, it *fakeItem, withData bool) addon.SyncItem {
	out := addon.SyncItem{Href: href, UID: it.uid, ETag: s.etag(it.rev), Modified: it.modified, Size: int64(len(it.data))}
	if withData {
		out.Data = slices.Clone(it.data)
	}
	return out
}

// SyncKind is Kind.
func (s *SyncSource) SyncKind() addon.SyncKind { return s.Kind }

// Collections lists person's own collections (the kind's first, then by
// key), then those shared with them and not hidden (by owner's name, then
// key).
func (s *SyncSource) Collections(_ context.Context, person addon.UserID) ([]addon.SyncCollectionRef, error) {
	defer s.mu.Unlock()
	if err := s.begin("Collections"); err != nil {
		return nil, err
	}
	out := []addon.SyncCollectionRef{{Key: string(s.Kind), Level: addonshare.Owner, Owner: person}}
	var mine, shared []addon.SyncCollectionRef
	for key, c := range s.extra {
		if c.owner == person {
			mine = append(mine, addon.SyncCollectionRef{Key: key, Level: addonshare.Owner, Owner: person})
		} else if _, l, err := s.open(person, key); err == nil {
			shared = append(shared, addon.SyncCollectionRef{Key: key, Level: l, Owner: c.owner, OwnerName: c.ownerName})
		}
	}
	slices.SortFunc(mine, func(a, b addon.SyncCollectionRef) int { return strings.Compare(a.Key, b.Key) })
	slices.SortFunc(shared, func(a, b addon.SyncCollectionRef) int {
		if c := strings.Compare(a.OwnerName, b.OwnerName); c != 0 {
			return c
		}
		return strings.Compare(a.Key, b.Key)
	})
	return append(append(out, mine...), shared...), nil
}

// Collection is the token, the properties a device set (for a shared
// collection, the colour and order the person chose), and person's level.
func (s *SyncSource) Collection(_ context.Context, person addon.UserID, key string) (addon.SyncCollection, error) {
	defer s.mu.Unlock()
	if err := s.begin("Collection"); err != nil {
		return addon.SyncCollection{}, err
	}
	c, l, err := s.open(person, key)
	if err != nil {
		return addon.SyncCollection{}, err
	}
	out := c.props
	out.Token = s.token(c.key, c.seq)
	if out.HomeZone == "" {
		out.HomeZone = "UTC"
	}
	out.Level = l
	if c.owner != person {
		out.OwnerName = c.ownerName
		v := c.views[person]
		out.Colour, out.Order = "", 0
		if v.Colour != nil {
			out.Colour = *v.Colour
		}
		if v.Order != nil {
			out.Order = *v.Order
		}
	}
	return out, nil
}

func (s *SyncSource) each(c *fakeCollection, withData bool, keep func(string, *fakeItem) bool, fn func(addon.SyncItem) error) error {
	hrefs := make([]string, 0, len(c.items))
	for h := range c.items {
		hrefs = append(hrefs, h)
	}
	slices.Sort(hrefs)
	for _, h := range hrefs {
		if it := c.items[h]; keep(h, it) {
			if err := fn(s.item(h, it, withData)); err != nil {
				return err
			}
		}
	}
	return nil
}

// Items lists every item, by name.
func (s *SyncSource) Items(_ context.Context, person addon.UserID, key string, withData bool, fn func(addon.SyncItem) error) error {
	defer s.mu.Unlock()
	if err := s.begin("Items"); err != nil {
		return err
	}
	c, _, err := s.open(person, key)
	if err != nil {
		return err
	}
	return s.each(c, withData, func(string, *fakeItem) bool { return true }, fn)
}

// Get gives the items of hrefs that exist, in the order asked; the others
// are left out.
func (s *SyncSource) Get(_ context.Context, person addon.UserID, key string, hrefs []string, withData bool, fn func(addon.SyncItem) error) error {
	defer s.mu.Unlock()
	if err := s.begin("Get"); err != nil {
		return err
	}
	c, _, err := s.open(person, key)
	if err != nil {
		return err
	}
	for _, h := range hrefs {
		if it := c.items[h]; it != nil {
			if err := fn(s.item(h, it, withData)); err != nil {
				return err
			}
		}
	}
	return nil
}

// Query filters by UID and by the span Seed gave.
func (s *SyncSource) Query(_ context.Context, person addon.UserID, key string, q addon.SyncQuery, withData bool, fn func(addon.SyncItem) error) error {
	defer s.mu.Unlock()
	if err := s.begin("Query"); err != nil {
		return err
	}
	c, _, err := s.open(person, key)
	if err != nil {
		return err
	}
	return s.each(c, withData, func(_ string, it *fakeItem) bool {
		if q.UID != "" && it.uid != q.UID {
			return false
		}
		if q.Range == nil || it.start.IsZero() {
			return true
		}
		end := it.end
		if end.IsZero() {
			end = it.start
		}
		return (q.Range.End.IsZero() || it.start.Before(q.Range.End)) &&
			(q.Range.Start.IsZero() || end.After(q.Range.Start) || !it.start.Before(q.Range.Start))
	}, fn)
}

// Changes lists what changed since token ("" for everything), and returns
// the current token; a token of another kind, generation or epoch, below
// the floor or ahead of the sequence is addon.ErrSyncTokenInvalid.
func (s *SyncSource) Changes(_ context.Context, person addon.UserID, key, token string, withData bool, fn func(addon.SyncChange) error) (string, error) {
	defer s.mu.Unlock()
	if err := s.begin("Changes"); err != nil {
		return "", err
	}
	c, _, err := s.open(person, key)
	if err != nil {
		return "", err
	}
	since := int64(-1)
	if token != "" {
		rest, ok := strings.CutPrefix(token, fmt.Sprintf("urn:orrby:sync:%s:%s:", c.key, s.prefix()))
		n, err := strconv.ParseInt(rest, 10, 64)
		if !ok || err != nil || n < c.floor || n > c.seq {
			return "", addon.ErrSyncTokenInvalid
		}
		since = n
	}
	err = s.each(c, withData, func(_ string, it *fakeItem) bool { return it.rev > since }, func(it addon.SyncItem) error {
		return fn(addon.SyncChange{Href: it.Href, Item: it})
	})
	if err != nil {
		return "", err
	}
	if since >= 0 {
		gone := make([]string, 0, len(c.gone))
		for h, seq := range c.gone {
			if seq > since {
				gone = append(gone, h)
			}
		}
		slices.Sort(gone)
		for _, h := range gone {
			if err := fn(addon.SyncChange{Href: h, Gone: true}); err != nil {
				return "", err
			}
		}
	}
	return s.token(c.key, c.seq), nil
}

func (s *SyncSource) matches(it *fakeItem, ifMatch []string) bool {
	if ifMatch == nil {
		return true
	}
	return it != nil && (slices.Contains(ifMatch, "*") || slices.Contains(ifMatch, s.etag(it.rev)))
}

// uidOf is the value of the first UID line of body.
func uidOf(body []byte) string {
	sc := bufio.NewScanner(bytes.NewReader(body))
	sc.Buffer(nil, len(body)+1)
	for sc.Scan() {
		if v, ok := strings.CutPrefix(sc.Text(), "UID:"); ok {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

var errPrecondition = &addon.SyncError{Status: 412, Code: "caldav_precondition_failed"}

// Put writes one item, with the conditions and the UID rule of CalDAV.
func (s *SyncSource) Put(_ context.Context, person addon.UserID, key string, p addon.SyncPut) (addon.SyncPutResult, error) {
	defer s.mu.Unlock()
	if err := s.begin("Put"); err != nil {
		return addon.SyncPutResult{}, err
	}
	c, l, err := s.open(person, key)
	if err != nil {
		return addon.SyncPutResult{}, err
	}
	if l < addonshare.Edit { // before the body is read (1.9.0, check 0)
		if c.items[p.Href] != nil {
			return addon.SyncPutResult{}, readOnly("write-content")
		}
		return addon.SyncPutResult{}, readOnly("bind")
	}
	if len(p.Body) > 1<<20 {
		return addon.SyncPutResult{}, &addon.SyncError{Status: 413, Code: "caldav_too_large",
			Element: "{urn:ietf:params:xml:ns:caldav}max-resource-size"}
	}
	uid := uidOf(p.Body)
	if uid == "" {
		return addon.SyncPutResult{}, &addon.SyncError{Status: 403, Code: "caldav_invalid",
			Element: "{urn:ietf:params:xml:ns:caldav}valid-calendar-object-resource"}
	}
	old := c.items[p.Href]
	if p.IfNoneMatch && old != nil || !s.matches(old, p.IfMatch) {
		return addon.SyncPutResult{}, errPrecondition
	}
	for h, it := range c.items {
		if h != p.Href && it.uid == uid {
			return addon.SyncPutResult{}, &addon.SyncError{Status: 403, Code: "caldav_uid_conflict",
				Element: "{urn:ietf:params:xml:ns:caldav}no-uid-conflict", Href: h}
		}
	}
	c.seq++
	it := &fakeItem{uid: uid, data: slices.Clone(p.Body), rev: c.seq, modified: time.Now().UTC()}
	if old != nil {
		it.start, it.end = old.start, old.end
	}
	c.items[p.Href] = it
	delete(c.gone, p.Href)
	return addon.SyncPutResult{ETag: s.etag(c.seq), Created: old == nil}, nil
}

// Delete removes one item and leaves its trace for Changes.
func (s *SyncSource) Delete(_ context.Context, person addon.UserID, key, href string, ifMatch []string) error {
	defer s.mu.Unlock()
	if err := s.begin("Delete"); err != nil {
		return err
	}
	c, l, err := s.open(person, key)
	if err != nil {
		return err
	}
	if l < addonshare.Edit {
		return readOnly("unbind")
	}
	old := c.items[href]
	if old == nil {
		return addon.ErrSyncNotFound
	}
	if !s.matches(old, ifMatch) {
		return errPrecondition
	}
	c.seq++
	delete(c.items, href)
	c.gone[href] = c.seq
	return nil
}

// SetProps keeps the name, colour and order a device set; they never
// advance the token. For anyone but the owner, the colour and order go to
// their views and a name is refused.
func (s *SyncSource) SetProps(_ context.Context, person addon.UserID, key string, p addon.SyncProps) error {
	defer s.mu.Unlock()
	if err := s.begin("SetProps"); err != nil {
		return err
	}
	c, _, err := s.open(person, key)
	if err != nil {
		return err
	}
	if c.owner != person {
		if p.Name != nil {
			return addon.ErrSyncNameRefused
		}
		v := c.views[person]
		if p.Colour != nil {
			v.Colour = p.Colour
		}
		if p.Order != nil {
			v.Order = p.Order
		}
		c.views[person] = v
		return nil
	}
	if p.Name != nil {
		c.props.Name = *p.Name
	}
	if p.Colour != nil {
		c.props.Colour = *p.Colour
	}
	if p.Order != nil {
		c.props.Order = *p.Order
	}
	return nil
}
