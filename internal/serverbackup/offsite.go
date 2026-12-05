package serverbackup

import (
	"sort"
	"time"
)

// The off-site copy (issue #54) sends the backups of the folder to an S3
// bucket and keeps the newest there. PlanOffsite decides what one copy does;
// running the plan is the API's.

// OffsiteKeepDefault, OffsiteKeepMax: the archives kept in the bucket.
// OffsitePrefixDefault: where they go in it.
const (
	OffsiteKeepDefault   = 14
	OffsiteKeepMax       = 365
	OffsitePrefixDefault = "orrby-backups/"
)

// ArchiveEntry is an archive of the folder or of the bucket.
type ArchiveEntry struct {
	Name string
	Size int64
}

// OffsitePlan is what one off-site copy does. A name of Send is always in
// Target, a name of Remove never is: the plan never sends an archive and
// removes it in the same copy.
type OffsitePlan struct {
	Target []string // the keep newest of both lists, newest first
	Send   []string // newest first
	Remove []string // newest first
}

// PlanOffsite decides what to send and what to remove. Only names ParseName
// takes count, each once (the first entry of a name gives its size); the
// others are ignored on both sides. A keep below 1 counts as 1.
//
//   - Target: the keep newest, by the date of the name, of both lists
//     together. The newest of the folder is always in it and takes one of
//     the keep places (as ToRemove's protect): after a clock that went back,
//     a name "from the future" in the bucket never keeps the new backup out.
//   - Send: each name of Target that the folder has and that the bucket
//     lacks or holds with another size.
//   - Remove: each name of the bucket outside Target.
//
// A name of the bucket with another size than in the folder is sent again
// only while it is in Target; one the folder does not have is kept as it
// is (the right size is not known). Pure.
func PlanOffsite(folder, bucket []ArchiveEntry, keep int) OffsitePlan {
	return PlanOffsiteWith(folder, bucket, keep, "")
}

// PlanOffsiteWith is PlanOffsite that also keeps written, the archive a
// backup just wrote to the folder, in Target (when the folder has it),
// where it takes one of the keep places too. After a clock that went back,
// the folder may hold a name "from the future" that sorts first: without
// this, a keep of 1 would send nothing new while the copy stays ok. Both
// protected names may then leave keep+1 archives in Target. Pure.
func PlanOffsiteWith(folder, bucket []ArchiveEntry, keep int, written string) OffsitePlan {
	keep = max(keep, 1)
	folderSize := parsedSizes(folder)
	bucketSize := parsedSizes(bucket)

	type dated struct {
		name string
		at   time.Time
	}
	var all []dated
	for name := range folderSize {
		at, _ := ParseName(name)
		all = append(all, dated{name, at})
	}
	for name := range bucketSize {
		if _, ok := folderSize[name]; ok {
			continue
		}
		at, _ := ParseName(name)
		all = append(all, dated{name, at})
	}
	// FileName is one name per second: no two names share a date.
	sort.Slice(all, func(i, j int) bool { return all[i].at.After(all[j].at) })

	protect := ""
	for _, d := range all {
		if _, ok := folderSize[d.name]; ok {
			protect = d.name // the newest of the folder
			break
		}
	}
	if _, ok := folderSize[written]; !ok || written == protect {
		written = ""
	}
	places := keep
	for _, p := range []string{protect, written} {
		if p != "" {
			places--
		}
	}
	inTarget := map[string]bool{}
	var plan OffsitePlan
	for _, d := range all {
		switch {
		case d.name == protect, d.name == written:
		case places > 0:
			places--
		default:
			continue
		}
		inTarget[d.name] = true
		plan.Target = append(plan.Target, d.name)
	}
	for _, name := range plan.Target {
		size, inFolder := folderSize[name]
		if !inFolder {
			continue
		}
		if got, inBucket := bucketSize[name]; !inBucket || got != size {
			plan.Send = append(plan.Send, name)
		}
	}
	for _, d := range all {
		if _, inBucket := bucketSize[d.name]; inBucket && !inTarget[d.name] {
			plan.Remove = append(plan.Remove, d.name)
		}
	}
	return plan
}

// parsedSizes maps each name ParseName takes to the size of its first entry.
func parsedSizes(entries []ArchiveEntry) map[string]int64 {
	m := make(map[string]int64, len(entries))
	for _, e := range entries {
		if _, ok := ParseName(e.Name); !ok {
			continue
		}
		if _, seen := m[e.Name]; !seen {
			m[e.Name] = e.Size
		}
	}
	return m
}
