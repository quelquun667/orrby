package history

import (
	"context"
	"fmt"
	"time"
)

// SpaceRoom is the room the old contents of one followed space take, with
// the cap that applies to it. It is the raw figure: whoever shows it judges
// what the viewer may see (addon.SpaceHistoryUsage).
type SpaceRoom struct {
	SpaceID  int64
	Floor    time.Time
	Versions int64
	Bytes    int64
	// HasQuota tells a space with a quota (CapBytes is QuotaSharePercent of
	// it) from one without (CapBytes 0: under the common cap).
	HasQuota bool
	CapBytes int64
}

// Room is the room the old contents take in every followed space.
type Room struct {
	Spaces []SpaceRoom
	// UnquotedBytes is what the spaces without a quota take together, and
	// UnquotedMaxBytes their cap in force (the default resolved).
	UnquotedBytes, UnquotedMaxBytes int64
}

// Room returns the room the old contents take, per followed space, and the
// caps the purge applies. It does not judge any right.
func (k *Keeper) Room(ctx context.Context) (Room, error) {
	s, err := k.settings(ctx)
	if err != nil {
		return Room{}, err
	}
	rows, err := k.q.HistoryUsage(ctx)
	if err != nil {
		return Room{}, fmt.Errorf("read the room of the history: %w", err)
	}
	if rows, err = effectiveQuotas(ctx, k.q, rows); err != nil {
		return Room{}, err
	}
	r := Room{Spaces: make([]SpaceRoom, 0, len(rows)), UnquotedMaxBytes: s.unquoted}
	for _, u := range rows {
		sr := SpaceRoom{SpaceID: u.SpaceID, Floor: time.Unix(u.FloorAt, 0).UTC(), Versions: u.Versions,
			Bytes: u.Bytes, HasQuota: u.QuotaBytes.Valid}
		if sr.HasQuota {
			sr.CapBytes = quotaCap(u.QuotaBytes.Int64)
		} else {
			r.UnquotedBytes += u.Bytes
		}
		r.Spaces = append(r.Spaces, sr)
	}
	return r, nil
}

// UnquotedCap returns the cap in force of the spaces without a quota, the
// default resolved, as Room and the purge apply it. It is the resolver the
// Reader's Config.UnquotedCap expects, and it does not read the room.
func (k *Keeper) UnquotedCap(ctx context.Context) (int64, error) {
	s, err := k.settings(ctx)
	if err != nil {
		return 0, err
	}
	return s.unquoted, nil
}
