package access

import (
	"reflect"
	"testing"
)

func TestMayManage(t *testing.T) {
	chain := Chain{inherits(user(alex, Full)), root(group(everyone, Write))}
	tests := []struct {
		name string
		p    Person
		s    Space
		want bool
	}{
		{"full by an entry", people[alex], shared, true},
		{"write is not enough", people[sam], shared, false},
		{"nothing", people[kim], mounted, false},
		{"an admin by session", people[admin], mounted, true},
		{"an admin through a token (IsAdmin false)", Person{UserID: admin, GroupIDs: []int64{everyone}}, mounted, false},
		{"the owner of a personal space", people[alex], personal(alex), false},
		{"an admin in a personal space", people[admin], personal(alex), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := MayManage(tt.p, tt.s, chain); got != tt.want {
				t.Errorf("MayManage = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestInherited(t *testing.T) {
	chain := Chain{
		inherits(user(kim, Read)),
		inherits(group(hr, Write)),
		breaks(user(sam, Full), group(everyone, Read)),
		root(group(everyone, Full)),
	}
	entries, at := Inherited(chain)
	want := []Entry{group(hr, Write), user(sam, Full), group(everyone, Read)}
	if !reflect.DeepEqual(entries, want) || !reflect.DeepEqual(at, []int{1, 2, 2}) {
		t.Errorf("Inherited = %v %v", entries, at)
	}
	if e, _ := Inherited(Chain{breaks(user(kim, Read)), root(user(sam, Full))}); e != nil {
		t.Errorf("a node that cuts inherits %v", e)
	}
	if e, _ := Inherited(Chain{root(user(sam, Full))}); e != nil {
		t.Errorf("the root inherits %v", e)
	}
	full, _ := Inherited(Chain{inherits(), inherits(), root(user(sam, Full))})
	if !reflect.DeepEqual(full, []Entry{user(sam, Full)}) {
		t.Errorf("up to the root: %v", full)
	}
}

func TestCopyInherited(t *testing.T) {
	own := []Entry{user(alex, Read)}
	inherited := []Entry{
		user(alex, Full),       // named in own: own wins
		group(hr, Read),        // copied, then raised by the next one
		group(hr, Write),       //
		user(kim, None),        // gives nothing: not copied
		group(everyone, Drop),  // copied
		group(trainees, Write), // copied
	}
	got := CopyInherited(own, inherited)
	want := []Entry{user(alex, Read), group(hr, Write), group(everyone, Drop), group(trainees, Write)}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("CopyInherited = %v, want %v", got, want)
	}
	if len(own) != 1 || own[0] != user(alex, Read) {
		t.Errorf("own was changed: %v", own)
	}
	// Copying keeps every level a person had: Effective on the node is the
	// same after the cut as before it, for everyone the request does not
	// name (alex's own entry is what was asked for him).
	before := Chain{inherits(own...), inherits(inherited[1:3]...), root(inherited[3:]...)}
	in, _ := Inherited(before)
	after := Chain{breaks(CopyInherited(own, in)...), root()}
	if got := Effective(people[alex], shared, after); got != Write {
		t.Errorf("alex after the cut: %v, want write (his own read, his group trainees' write; not his inherited full)", got)
	}
	for id, p := range people {
		if id == alex {
			continue
		}
		if b, a := Effective(p, shared, before), Effective(p, shared, after); b != a {
			t.Errorf("person %d: %v before the cut, %v after", id, b, a)
		}
	}
}

func TestInOwnPersonalSpace(t *testing.T) {
	tests := []struct {
		name string
		p    Person
		s    Space
		want bool
	}{
		{"the owner in their personal space", people[alex], personal(alex), true},
		{"another person in a personal space", people[sam], personal(alex), false},
		{"an admin in another person's personal space", people[admin], personal(alex), false},
		{"the owner id set on a shared space", people[alex], Space{Kind: Shared, OwnerID: alex}, false},
		{"anyone in a mounted space", people[alex], mounted, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := InOwnPersonalSpace(tt.p, tt.s); got != tt.want {
				t.Errorf("InOwnPersonalSpace = %v, want %v", got, tt.want)
			}
		})
	}
}
