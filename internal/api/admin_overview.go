package api

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/quelquun667/orrby/internal/checkup"
	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/quota"
	"github.com/quelquun667/orrby/internal/storage"
)

// Administration > Overview (#278): GET /admin/overview, read only
// (AdminOverview in types.ts). Administrators only, never a token (it is
// under /admin). It reuses what the other pages read, with their rules and
// not a copy of them: ListUsedBytes and ListTeamSpaceUsedBytes for the bytes,
// internal/quota for the limits and the states, internal/checkup for the
// alerts. The ranking and the watch list are pure functions
// (quota.Rank, quota.Watch, quota.GroupUsed, attentionFindings, growthOf).

// overviewGrowthDays is the period of disk.growth30dBytes.
const overviewGrowthDays = 30

type overviewEntryJSON struct {
	Kind       string `json:"kind"`
	ID         int64  `json:"id"`
	Name       string `json:"name"`
	UsedBytes  int64  `json:"usedBytes"`
	LimitBytes *int64 `json:"limitBytes"`
	State      string `json:"state"`
}

type overviewJSON struct {
	Disk struct {
		TotalBytes     int64  `json:"totalBytes"`
		UsedBytes      int64  `json:"usedBytes"`
		FreeBytes      int64  `json:"freeBytes"`
		Growth30dBytes *int64 `json:"growth30dBytes"`
	} `json:"disk"`
	Split struct {
		PersonalBytes         int64 `json:"personalBytes"`
		TeamBytes             int64 `json:"teamBytes"`
		VersionsAndTrashBytes int64 `json:"versionsAndTrashBytes"`
	} `json:"split"`
	TopUsers   []overviewEntryJSON `json:"topUsers"`
	TopGroups  []overviewEntryJSON `json:"topGroups"`
	TeamSpaces []overviewEntryJSON `json:"teamSpaces"`
	// TeamSpacesBytes is what all the team spaces count, trash included: the
	// sum of their lines and of their quotas, which Split.TeamBytes (live
	// files only, the trash being counted apart) is not (#298).
	TeamSpacesBytes int64               `json:"teamSpacesBytes"`
	Watch           []overviewEntryJSON `json:"watch"`
	// Refused30d counts the uploads refused these 30 days, by a quota and by
	// a file type rule, from the audit log (upload.refused, #277).
	Refused30d struct {
		Quota    int `json:"quota"`
		FileType int `json:"fileType"`
	} `json:"refused30d"`
	Findings []checkup.Finding `json:"findings"`
	// BackupAlert: the last automatic backup of the server failed
	// (issue #23), or else the last off-site copy (kind, issue #54); null
	// otherwise.
	BackupAlert *overviewBackupAlertJSON `json:"backup_alert"`
}

// The kinds of backup_alert.
const (
	backupAlertBackup  = "backup"
	backupAlertOffsite = "offsite"
)

// overviewBackupAlertJSON is backup_alert, with its kind.
type overviewBackupAlertJSON struct {
	Kind string `json:"kind"`
	backupAlertJSON
}

// overviewBackupAlert is the backup's alert when there is one (without a
// backup, no copy), else the off-site copy's; nil when neither.
func (s *Server) overviewBackupAlert(ctx context.Context) (*overviewBackupAlertJSON, error) {
	a, err := s.backupAlert(ctx)
	if err != nil {
		return nil, err
	}
	if a != nil {
		return &overviewBackupAlertJSON{Kind: backupAlertBackup, backupAlertJSON: *a}, nil
	}
	var copyAlert backupAlertJSON
	ok, err := s.backupSettingJSON(ctx, offsiteAlertKey, &copyAlert)
	if err != nil || !ok {
		return nil, err
	}
	return &overviewBackupAlertJSON{Kind: backupAlertOffsite, backupAlertJSON: copyAlert}, nil
}

func overviewEntries(list []quota.Entry) []overviewEntryJSON {
	out := make([]overviewEntryJSON, 0, len(list))
	for _, e := range list {
		out = append(out, overviewEntryJSON{Kind: e.Kind, ID: e.ID, Name: e.Name, UsedBytes: e.Used,
			LimitBytes: e.Limit, State: string(cmp.Or(e.State, quota.StateOK))})
	}
	return out
}

func (s *Server) adminOverview(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var out overviewJSON

	split, err := s.q.OverviewSplit(ctx)
	if err != nil {
		s.internalError(w, r, fmt.Errorf("overview: split: %w", err))
		return
	}
	out.Split.PersonalBytes, out.Split.TeamBytes = split.PersonalBytes, split.TeamBytes
	out.Split.VersionsAndTrashBytes = split.TrashBytes + split.VersionsBytes
	out.Disk.UsedBytes = out.Split.PersonalBytes + out.Split.TeamBytes + out.Split.VersionsAndTrashBytes

	now := s.now()
	growth, err := s.q.OverviewGrowth(ctx, now.AddDate(0, 0, -overviewGrowthDays).Unix())
	if err != nil {
		s.internalError(w, r, fmt.Errorf("overview: growth: %w", err))
		return
	}
	if g, ok := growthOf(growth.AddedBytes, growth.OldestAt, now, overviewGrowthDays); ok {
		out.Disk.Growth30dBytes = &g
	}

	total, free, diskErr := s.overviewDisk(ctx)
	if diskErr == nil {
		out.Disk.TotalBytes, out.Disk.FreeBytes = clampInt64(total), clampInt64(free)
	}

	users, groups, spaces, err := s.overviewLists(ctx)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	out.TopUsers = overviewEntries(quota.Rank(users.all, quota.OverviewTop))
	out.TopGroups = overviewEntries(quota.Rank(groups, quota.OverviewTop))
	out.TeamSpaces = overviewEntries(quota.Rank(spaces, quota.OverviewTop))
	for _, e := range spaces {
		out.TeamSpacesBytes += e.Used
	}
	out.Watch = overviewEntries(quota.Watch(slices.Concat(users.active, spaces)))

	out.Findings = attentionFindings(s.overviewCheckup(ctx, total, free, diskErr))
	quotaN, fileTypeN, err := s.refusedUploads30d(ctx)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	out.Refused30d.Quota, out.Refused30d.FileType = int(quotaN), int(fileTypeN)
	alert, err := s.overviewBackupAlert(ctx)
	if err != nil {
		s.internalError(w, r, fmt.Errorf("overview: backup alert: %w", err))
		return
	}
	out.BackupAlert = alert
	writeJSON(w, http.StatusOK, out)
}

// growthOf is the growth shown: the bytes of the files created in the last
// days days, once the server holds a file older than that (oldest, Unix
// seconds, 0 when there is none), else none.
func growthOf(added, oldest int64, now time.Time, days int) (int64, bool) {
	if oldest <= 0 || oldest > now.AddDate(0, 0, -days).Unix() {
		return 0, false
	}
	return added, true
}

var errNoLocalDisk = errors.New("no local disk to measure")

// overviewDisk measures the disk of the data folder, only with the local
// storage (S3 keeps no files there).
func (s *Server) overviewDisk(ctx context.Context) (total, free uint64, err error) {
	backend, err := s.setting(ctx, storage.SettingKind, storage.KindLocal)
	if err != nil {
		return 0, 0, err
	}
	if backend != storage.KindLocal || s.dataDir == "" {
		return 0, 0, errNoLocalDisk
	}
	total, free, err = s.statDisk(ctx)
	if err != nil {
		s.logger.WarnContext(ctx, "overview: disk usage", "error", err.Error())
	}
	return total, free, err
}

// overviewList is the people of the overview: all of them for the ranking,
// the enabled ones for the watch list (nobody reads the alert of a
// disabled account).
type overviewList struct{ all, active []quota.Entry }

// overviewLists reads the people, the groups and the team spaces with
// their bytes, limits and states.
func (s *Server) overviewLists(ctx context.Context) (users overviewList, groups, spaces []quota.Entry, err error) {
	defaults, err := quota.LoadDefaults(ctx, s.q)
	if err != nil {
		return users, nil, nil, err
	}
	people, err := s.q.ListUsers(ctx)
	if err != nil {
		return users, nil, nil, fmt.Errorf("overview: users: %w", err)
	}
	usage, err := s.q.ListUsedBytes(ctx)
	if err != nil {
		return users, nil, nil, fmt.Errorf("overview: used bytes: %w", err)
	}
	used := make(map[int64]int64, len(usage))
	for _, u := range usage {
		used[u.UserID] = u.UsedBytes
	}
	groupRows, err := s.q.ListGroups(ctx)
	if err != nil {
		return users, nil, nil, fmt.Errorf("overview: groups: %w", err)
	}
	settings := make(map[int64]quota.GroupSettings, len(groupRows))
	for _, g := range groupRows {
		settings[g.ID] = quota.GroupOf(store.Group{ID: g.ID, QuotaBytes: g.QuotaBytes, QuotaUnlimited: g.QuotaUnlimited,
			QuotaAlertPercent: g.QuotaAlertPercent, QuotaFullMode: g.QuotaFullMode})
	}
	pairs, err := s.q.ListGroupMemberships(ctx)
	if err != nil {
		return users, nil, nil, fmt.Errorf("overview: memberships: %w", err)
	}
	ofUser := map[int64][]quota.GroupSettings{}
	members := map[int64][]int64{}
	for _, p := range pairs {
		ofUser[p.UserID] = append(ofUser[p.UserID], settings[p.GroupID])
		members[p.GroupID] = append(members[p.GroupID], p.UserID)
	}
	for _, u := range people {
		e := quota.ForPerson(quota.UserSettings(u), ofUser[u.ID], defaults)
		entry := quota.Entry{Kind: quota.KindUser, ID: u.ID, Name: u.Username, Used: used[u.ID],
			Limit: e.Limit, State: e.State(used[u.ID])}
		users.all = append(users.all, entry)
		if !u.Disabled {
			users.active = append(users.active, entry)
		}
	}
	byGroup := quota.GroupUsed(members, used)
	for _, g := range groupRows {
		groups = append(groups, quota.Entry{Kind: quota.KindGroup, ID: g.ID, Name: g.Name, Used: byGroup[g.ID], State: quota.StateOK})
	}
	teams, err := s.q.ListTeamSpaces(ctx)
	if err != nil {
		return users, nil, nil, fmt.Errorf("overview: team spaces: %w", err)
	}
	teamUsed, err := s.q.ListTeamSpaceUsedBytes(ctx)
	if err != nil {
		return users, nil, nil, fmt.Errorf("overview: team space bytes: %w", err)
	}
	spaceUsed := make(map[int64]int64, len(teamUsed))
	for _, t := range teamUsed {
		spaceUsed[t.SpaceID] = t.UsedBytes
	}
	for _, sp := range teams {
		e := quota.ForSpace(quota.SpaceSettings(sp), defaults)
		spaces = append(spaces, quota.Entry{Kind: quota.KindSpace, ID: sp.ID, Name: sp.Name, Used: spaceUsed[sp.ID],
			Limit: e.Limit, State: e.State(spaceUsed[sp.ID])})
	}
	return users, groups, spaces, nil
}

// overviewCheckup runs the storage checkup without what goes out on the
// network (the S3 test and the certificate: the overview opens often, and
// Administration > Storage runs the full one), reusing the disk it already
// measured.
func (s *Server) overviewCheckup(ctx context.Context, total, free uint64, diskErr error) []checkup.Finding {
	_, st := s.blobs.Current()
	in, err := s.checkupInput(ctx, st, &storage.S3Config{})
	if err != nil {
		s.logger.WarnContext(ctx, "overview: checkup input", "error", err.Error())
		return nil
	}
	in.BaseURL = ""
	c := s.checker
	c.Disk = func(string) (checkup.DiskUsage, error) {
		if diskErr != nil {
			return checkup.DiskUsage{}, diskErr
		}
		return checkup.DiskUsage{Total: clampInt64(total), Free: clampInt64(free)}, nil
	}
	c.TestS3 = func(context.Context, storage.S3Config) storage.S3TestReport { return storage.S3TestReport{} }
	return c.Run(ctx, in).Findings
}

// attentionFindings keeps the findings that ask for a look: problems, then
// warnings, each in the checkup's order. Unchecked and ok ones are left out
// (the overview is not the checkup).
func attentionFindings(in []checkup.Finding) []checkup.Finding {
	out := make([]checkup.Finding, 0, len(in))
	for _, status := range []checkup.Status{checkup.Problem, checkup.Warning} {
		for _, f := range in {
			if f.Status == status {
				out = append(out, f)
			}
		}
	}
	return out
}
