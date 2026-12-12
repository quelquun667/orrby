package caldav

import (
	"errors"
	"io"
	"mime"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/addon/calobj"
	"github.com/quelquun667/orrby/internal/addonshare"
)

// etagList reads an If-Match or If-None-Match value: "*" or a list of
// entity tags, kept as sent (a weak one never matches, comparison being
// strong). nil when the header is absent. Pure.
func etagList(values []string) []string {
	if len(values) == 0 {
		return nil
	}
	out := []string{}
	for _, v := range values {
		for _, tag := range strings.Split(v, ",") {
			if tag = strings.TrimSpace(tag); tag != "" {
				out = append(out, tag)
			}
		}
	}
	return out
}

// calendarType reports whether a PUT's Content-Type is text/calendar, its
// parameters free; an absent one is taken as such. Pure.
func calendarType(v string) bool {
	if strings.TrimSpace(v) == "" {
		return true
	}
	mt, _, err := mime.ParseMediaType(v)
	return err == nil && mt == "text/calendar"
}

func (c *call) get() {
	if !c.open() {
		return
	}
	withData := c.r.Method == http.MethodGet
	var item *addon.SyncItem
	err := c.src.Get(c.r.Context(), c.who.ID, c.key(), []string{c.t.name}, withData, func(it addon.SyncItem) error {
		if it.Href == c.t.name {
			item = &it
		}
		return nil
	})
	if err == nil && item == nil {
		err = errNotFound
	}
	if err != nil {
		c.fail(err, false)
		return
	}
	h := c.w.Header()
	h.Set("ETag", item.ETag)
	if !item.Modified.IsZero() {
		h.Set("Last-Modified", item.Modified.UTC().Format(http.TimeFormat))
	}
	h.Set("Cache-Control", "private, no-cache")
	if none := etagList(c.r.Header.Values("If-None-Match")); slices.Contains(none, "*") || slices.Contains(none, item.ETag) {
		c.w.WriteHeader(http.StatusNotModified)
		return
	}
	h.Set("Content-Type", "text/calendar; charset=utf-8")
	h.Set("Content-Length", strconv.FormatInt(item.Size, 10))
	c.w.WriteHeader(http.StatusOK)
	if withData {
		_, _ = c.w.Write(item.Data)
	}
}

func (c *call) put() {
	ctx := c.r.Context()
	refuse := func(err error) {
		if e := asDAVError(err, c.collHref(), c.itemHref()); e != nil {
			c.h.Logger().InfoContext(ctx, "caldav: put refused", "code", e.code, "collection", c.t.key,
				"user_agent", c.r.UserAgent())
		}
		c.fail(err, false)
	}
	// Check 0 (1.9.0): the level, before the body is read, so that a person
	// who may not write learns nothing of what a text would have met.
	if err := c.load(); err != nil {
		refuse(err)
		return
	}
	if c.col.Level < addonshare.Edit {
		exists := false
		err := c.src.Get(ctx, c.who.ID, c.key(), []string{c.t.name}, false, func(it addon.SyncItem) error {
			exists = exists || it.Href == c.t.name
			return nil
		})
		switch {
		case err != nil:
			refuse(err)
		case exists:
			refuse(readOnly("write-content", c.itemHref()))
		default:
			refuse(readOnly("bind", c.collHref()))
		}
		return
	}
	if !calendarType(c.r.Header.Get("Content-Type")) {
		refuse(errWrongType)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(c.w, c.r.Body, calobj.MaxResource))
	if err != nil {
		var tooBig *http.MaxBytesError
		switch {
		case errors.As(err, &tooBig):
			refuse(errResourceTooBig)
		case ctx.Err() == nil:
			// A body that cannot be read (a chunked one cut or malformed):
			// net/http would answer 200 with nothing.
			refuse(errBadBody)
		}
		return // the client went away
	}
	if _, err := calobj.Parse(ctx, body, string(c.t.syncKind())); err != nil {
		refuse(err)
		return
	}
	p := addon.SyncPut{Href: c.t.name, Body: body, IfMatch: etagList(c.r.Header.Values("If-Match"))}
	p.IfNoneMatch = slices.Contains(etagList(c.r.Header.Values("If-None-Match")), "*")
	res, err := c.src.Put(ctx, c.who.ID, c.key(), p)
	if err != nil {
		refuse(err)
		return
	}
	c.w.Header().Set("ETag", res.ETag)
	if res.Created {
		c.w.WriteHeader(http.StatusCreated)
		return
	}
	c.w.WriteHeader(http.StatusNoContent)
}

func (c *call) delete() {
	if !c.open() {
		return
	}
	if c.col.Level < addonshare.Edit {
		// The right to remove is the collection's (RFC 3744 section 7.1.1).
		writeError(c.w, readOnly("unbind", c.collHref()))
		return
	}
	err := c.src.Delete(c.r.Context(), c.who.ID, c.key(), c.t.name, etagList(c.r.Header.Values("If-Match")))
	if err != nil {
		c.fail(err, false)
		return
	}
	c.w.WriteHeader(http.StatusNoContent)
}
