// Package all is the one hand-written list of the addons compiled into
// Orrby. Compiled does not mean added: an addon here stays asleep, with no
// table, route or task, until an admin adds it.
//
// To ship a new addon, add its constructor to builtin below. Packages under
// internal/addons/ may import internal/addon, internal/access and their own
// code, and nothing else of the core: it goes through addon.Host (a test of
// internal/addon enforces it).
package all

import (
	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/addons/caldav"
	"github.com/quelquun667/orrby/internal/addons/calendar"
	"github.com/quelquun667/orrby/internal/addons/convert"
	"github.com/quelquun667/orrby/internal/addons/devices"
	"github.com/quelquun667/orrby/internal/addons/entra"
	"github.com/quelquun667/orrby/internal/addons/history"
	"github.com/quelquun667/orrby/internal/addons/ldap"
	"github.com/quelquun667/orrby/internal/addons/notes"
	"github.com/quelquun667/orrby/internal/addons/ntfsimport"
	"github.com/quelquun667/orrby/internal/addons/reminders"
	"github.com/quelquun667/orrby/internal/addons/sso"
	"github.com/quelquun667/orrby/internal/addons/videopreviews"
	"github.com/quelquun667/orrby/internal/addons/webdav"
)

// builtin lists the shipped addons, in the order Administration shows them.
var builtin = []func() addon.Addon{
	func() addon.Addon { return notes.New() },
	func() addon.Addon { return reminders.New() },
	func() addon.Addon { return calendar.New() },
	// After the Calendar and the Reminders, whose sources it serves (#68).
	func() addon.Addon { return caldav.New() },
	func() addon.Addon { return videopreviews.New() },
	func() addon.Addon { return history.New() },
	func() addon.Addon { return convert.New() },
	func() addon.Addon { return devices.New() },
	func() addon.Addon { return webdav.New() },
	func() addon.Addon { return ntfsimport.New() },
	func() addon.Addon { return sso.New() },
	func() addon.Addon { return ldap.New() },
	// After ldap: with both added, the second stays in error (one directory
	// at a time, owner's decision, 2026-12-15).
	func() addon.Addon { return entra.New() },
}

// extra holds addons registered by files built only with a build tag (the
// sample addon with -tags addontest); it is empty in a release build.
var extra []func() addon.Addon

// Addons returns a new instance of every compiled addon.
func Addons() []addon.Addon {
	out := make([]addon.Addon, 0, len(builtin)+len(extra))
	for _, list := range [][]func() addon.Addon{builtin, extra} {
		for _, newAddon := range list {
			out = append(out, newAddon())
		}
	}
	return out
}
