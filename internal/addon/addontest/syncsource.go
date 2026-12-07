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
)

// SyncSource is an in-memory addon.SyncSource (#68), for the tests of the
// caldav addon. It keeps each owner's items by name, counts revisions in
// one sequence per owner as the real sources do, and writes ETags and sync
// tokens in the contract's forms ("<gen>.<epoch>.<revision>" and
// urn:orrby:sync:<kind>:<gen>.<epoch>:<seq>). It reads only the UID line of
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
	calls  []string
}

type fakeCollection struct {
	seq, floor int64
	items      map[string]*fakeItem
	gone       map[string]int64
	props      addon.SyncCollection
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
		c = &fakeCollection{items: map[string]*fakeItem{}, gone: map[string]int64{}}
		s.owners[owner] = c
	}
	return c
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

func (s *SyncSource) token(seq int64) string {
	return fmt.Sprintf("urn:orrby:sync:%s:%s:%d", s.Kind, s.prefix(), seq)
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

// Collection is the token and the properties a device set.
func (s *SyncSource) Collection(_ context.Context, owner addon.UserID) (addon.SyncCollection, error) {
	defer s.mu.Unlock()
	if err := s.begin("Collection"); err != nil {
		return addon.SyncCollection{}, err
	}
	c := s.col(owner)
	out := c.props
	out.Token = s.token(c.seq)
	if out.HomeZone == "" {
		out.HomeZone = "UTC"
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
func (s *SyncSource) Items(_ context.Context, owner addon.UserID, withData bool, fn func(addon.SyncItem) error) error {
	defer s.mu.Unlock()
	if err := s.begin("Items"); err != nil {
		return err
	}
	return s.each(s.col(owner), withData, func(string, *fakeItem) bool { return true }, fn)
}

// Get gives the items of hrefs that exist, in the order asked; the others
// are left out.
func (s *SyncSource) Get(_ context.Context, owner addon.UserID, hrefs []string, withData bool, fn func(addon.SyncItem) error) error {
	defer s.mu.Unlock()
	if err := s.begin("Get"); err != nil {
		return err
	}
	c := s.col(owner)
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
func (s *SyncSource) Query(_ context.Context, owner addon.UserID, q addon.SyncQuery, withData bool, fn func(addon.SyncItem) error) error {
	defer s.mu.Unlock()
	if err := s.begin("Query"); err != nil {
		return err
	}
	return s.each(s.col(owner), withData, func(_ string, it *fakeItem) bool {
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
func (s *SyncSource) Changes(_ context.Context, owner addon.UserID, token string, withData bool, fn func(addon.SyncChange) error) (string, error) {
	defer s.mu.Unlock()
	if err := s.begin("Changes"); err != nil {
		return "", err
	}
	c := s.col(owner)
	since := int64(-1)
	if token != "" {
		rest, ok := strings.CutPrefix(token, fmt.Sprintf("urn:orrby:sync:%s:%s:", s.Kind, s.prefix()))
		n, err := strconv.ParseInt(rest, 10, 64)
		if !ok || err != nil || n < c.floor || n > c.seq {
			return "", addon.ErrSyncTokenInvalid
		}
		since = n
	}
	err := s.each(c, withData, func(_ string, it *fakeItem) bool { return it.rev > since }, func(it addon.SyncItem) error {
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
	return s.token(c.seq), nil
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
func (s *SyncSource) Put(_ context.Context, owner addon.UserID, p addon.SyncPut) (addon.SyncPutResult, error) {
	defer s.mu.Unlock()
	if err := s.begin("Put"); err != nil {
		return addon.SyncPutResult{}, err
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
	c := s.col(owner)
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
func (s *SyncSource) Delete(_ context.Context, owner addon.UserID, href string, ifMatch []string) error {
	defer s.mu.Unlock()
	if err := s.begin("Delete"); err != nil {
		return err
	}
	c := s.col(owner)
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
// advance the token.
func (s *SyncSource) SetProps(_ context.Context, owner addon.UserID, p addon.SyncProps) error {
	defer s.mu.Unlock()
	if err := s.begin("SetProps"); err != nil {
		return err
	}
	c := s.col(owner)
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
