package space

import (
	"errors"
	"testing"
)

// The names Orrby reserves in a mounted space, in every spelling a
// case-insensitive disk takes for them (#329). The spellings below are the
// ones a casefold tmpfs of kernel 7.0 opens as .trash or .orrby-x
// (TestMountedTrashCaseInsensitiveDisk checks the disk side).
var (
	trashSpellings = []string{
		".trash", ".TRASH", ".Trash", ".tRaSh",
		".tra\u017fh", ".TRA\u017fH", // long s
		".tr\u200dash", // zero width joiner (kept by files.ValidateName)
		".tr\u200cash", // zero width non-joiner
		".trash\u200b", // zero width space
		".tr\u00adash", // soft hyphen
		".tr\ufe0fash", // variation selector 16
		"\u2060.trash", // word joiner
		".tra\u034fsh", // combining grapheme joiner
	}
	notTrash = []string{
		"trash", ".trash2", ".tras", "..trash", ".trash.", "x.trash",
		".trash\u0301", // combining acute: a disk keeps it (NFD)
		".\uff54rash",  // fullwidth t: no disk folds it (NFKD only)
	}
	tempSpellings = []string{
		".orrby-", ".orrby-part-1", ".ORRBY-part-1", ".Orrby-x", ".oRRBY-write-test-1",
		".or\u200drby-x", "\u00ad.orrby-x", ".orrby\u200b-x",
	}
	notTemp = []string{
		"orrby-x", ".orrbyx", ".orrby", "x.orrby-", ".orrby\u2010x" /* hyphen U+2010 */, ".orr-by-x",
	}
)

func TestIsReservedEverySpelling(t *testing.T) {
	for _, name := range trashSpellings {
		if !IsReserved("", name) {
			t.Errorf("IsReserved(root, %q) = false: a disk opens it as .trash", name)
		}
		if IsReserved("RH", name) {
			t.Errorf("IsReserved(RH, %q) = true: only the root's .trash is Orrby's", name)
		}
	}
	for _, name := range notTrash {
		if IsReserved("", name) {
			t.Errorf("IsReserved(root, %q) = true: no disk takes it for .trash", name)
		}
	}
	for _, name := range tempSpellings {
		for _, dir := range []string{"", "RH/Paie"} {
			if !IsReserved(dir, name) {
				t.Errorf("IsReserved(%q, %q) = false: a disk takes it for a name of TempPrefix", dir, name)
			}
		}
	}
	for _, name := range notTemp {
		if IsReserved("RH", name) {
			t.Errorf("IsReserved(RH, %q) = true: not a name of TempPrefix", name)
		}
	}
}

// Join is what every write of a person goes through (Mkdir, Write, Rename,
// Move, Restore): no spelling of .trash at the root, nor of TempPrefix.
func TestJoinRefusesEverySpellingOfReservedNames(t *testing.T) {
	for _, name := range trashSpellings {
		if _, err := Join("", name); !errors.Is(err, ErrReserved) {
			t.Errorf("Join(root, %q) = %v, want ErrReserved", name, err)
		}
		if got, err := Join("RH", name); err != nil || got != "RH/"+name {
			t.Errorf("Join(RH, %q) = %q, %v: an ordinary name below the root", name, got, err)
		}
	}
	for _, name := range tempSpellings {
		if _, err := Join("RH", name); !errors.Is(err, ErrReserved) {
			t.Errorf("Join(RH, %q) = %v, want ErrReserved", name, err)
		}
		if err := ValidName(name); !errors.Is(err, ErrReserved) {
			t.Errorf("ValidName(%q) = %v, want ErrReserved", name, err)
		}
	}
	for _, name := range append(append([]string{}, notTrash...), notTemp...) {
		if _, err := Join("", name); err != nil {
			t.Errorf("Join(root, %q) = %v, want it allowed", name, err)
		}
	}
}

// CleanRel guards every path a request names: a path through another
// spelling of .trash or of TempPrefix reaches nothing.
func TestCleanRelRefusesEverySpellingOfReservedNames(t *testing.T) {
	for _, name := range trashSpellings {
		for _, rel := range []string{name, name + "/b1", name + "/b1/salaires.txt"} {
			if _, err := CleanRel(rel); !errors.Is(err, ErrReserved) {
				t.Errorf("CleanRel(%q) = %v, want ErrReserved", rel, err)
			}
		}
		if _, err := CleanRel("RH/" + name); err != nil {
			t.Errorf("CleanRel(RH/%q) = %v, want it allowed", name, err)
		}
	}
	for _, name := range tempSpellings {
		if _, err := CleanRel("RH/" + name + "/x"); !errors.Is(err, ErrReserved) {
			t.Errorf("CleanRel(RH/%q/x) = %v, want ErrReserved", name, err)
		}
	}
	// The index's own trash paths stay exactly .trash/...: another
	// spelling is not a path in the trash.
	if _, err := CleanTrashRel(".Trash/b1/x"); err == nil {
		t.Error("CleanTrashRel(.Trash/b1/x) accepted")
	}
	if _, err := relName(".Trash/b1/x"); !errors.Is(err, ErrReserved) {
		t.Errorf("relName(.Trash/b1/x) = %v, want ErrReserved", err)
	}
}

// The scanner never indexes another spelling of .trash at the root (it
// would be an ordinary folder of the root, holding what others trash), nor
// of TempPrefix anywhere.
func TestIndexableSkipsEverySpellingOfReservedNames(t *testing.T) {
	for _, name := range trashSpellings {
		if why := Indexable("", name, true); why != SkipReserved {
			t.Errorf("Indexable(root, %q, shown) = %q, want reserved", name, why)
		}
		if why := Indexable("RH", name, true); why != SkipNone {
			t.Errorf("Indexable(RH, %q, shown) = %q, want indexed", name, why)
		}
	}
	for _, name := range tempSpellings {
		if why := Indexable("RH", name, true); why != SkipReserved {
			t.Errorf("Indexable(RH, %q, shown) = %q, want reserved", name, why)
		}
	}
	for _, name := range notTrash {
		if why := Indexable("", name, true); why != SkipNone {
			t.Errorf("Indexable(root, %q, shown) = %q, want indexed", name, why)
		}
	}
}
