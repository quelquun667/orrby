# Sync your calendar and reminders (CalDAV)

Last checked: 2026-12-07, on a binary built from the source of this change (`make build`, version `v1.5.0-55-g95e06b79`, schema 39, local storage, a new database, Alex as a user, the components Calendar, Reminders and **Calendar sync (CalDAV)** added), with `curl` 8, vdirsyncer 0.21.0 and the Python library `caldav` 1.6.0. Tried: discovery, sign-in with a token, the account's password refused, a read-only token, sending, reading back and deleting an event, `calendar-query`, `sync-collection`, every refusal and limit of this page (1,300 requests in a minute, 201 properties, 1,001 addresses, 17 filters, a date of 1899, a second UID, 1 MiB + 1, `Depth: infinity`, `MKCALENDAR`), the library's discovery, search by UID and `todo.complete`, vdirsyncer in both directions with its configuration below, `orrby sync renew`, and the log line of a database put back. **Not tried: Apple (iPhone, iPad, Mac), Thunderbird, DAVx⁵ and GNOME**: the machine of the trial has no screen and no phone. What this page says of them is read from their documentation and from files that imitate what they write, and each of them says so below. `sync-collection` with `Depth: 1` and the library's `objects_by_sync_token` were tried on a binary rebuilt from the branch a little later (`v1.5.0-63-g2a05ab54`). A reverse proxy in front was tried on 2026-12-07 with the nginx and Caddy examples of [Installation](installation.md#behind-a-reverse-proxy), in front of the 1.6.0 image ([below](#behind-a-reverse-proxy)). The figures of 10,000 series come from the trial of the same day on the same build, and a file of 10,000 weekly events.

The calendars and lists of 1.9.0 (several per person, and shared ones: [below](#several-calendars-and-lists-and-shared-ones)) were checked on 2026-12-12 by the tests of the component only, with a source that imitates the Calendar and the Reminders: **not yet on a binary, and on no device**.

The series written in UTC of 1.14.0 ([Time zones](#time-zones)) were checked on 2026-12-27 by the tests of the Calendar, the Reminders and the web page, and on the real binary of 1.14.0 (an update from the image of 1.13.2, then the form in a browser, and going back; see [Upgrade](upgrade.md#from-1132-to-1140)): **on no device**.

With the **Calendar sync (CalDAV)** component, the events of your **Calendar** and the things to do of your **Reminders** open in the calendar and tasks apps of your phone and computer, and what you change there shows in Orrby, and the other way round. An administrator adds it once in **Administration** > **Components** (or `orrby install caldav`), and it needs the Calendar, the Reminders or both. Each person then finds the address and the steps in **My account**, in the block **Sync your calendar**, next to their API tokens.

## What it does, and what it does not

- Each of your **calendars** and each of your **lists of reminders** is a calendar on your devices, and so is each one **shared with you**, unless you hid it in the web ([below](#several-calendars-and-lists-and-shared-ones)). A phone cannot create one: `MKCALENDAR` is refused (`405`), and Apple then says it cannot create a calendar on this account. You make them, and share them, in the web.
- It is **not** a place to invite people: it does not send or answer invitations (no iTIP, no `METHOD`), and it has **no CardDAV** (no contacts).
- A device **reads and writes** an event or a reminder, and Orrby keeps what it wrote: see [What Orrby keeps](#what-orrby-keeps).
- It holds no memory and runs no task while nobody syncs, and it has no table of its own: what it serves lives in the tables of the Calendar and the Reminders. Removing it (with its data kept, or erased: there is nothing to erase) changes nothing in them; the devices get `404`, and adding it again gives the same ETags. Removing the Calendar while the Reminders stay removes the calendar from the devices, which do not touch Orrby; adding it again later makes them load it again, empty if its data was erased.

## The address, the user name and the password

- **Address**: `https://<your Orrby>/api/v1/addons/caldav/`. Apple, DAVx⁵ and Thunderbird also find it from the host name alone, because Orrby answers `/.well-known/caldav` with a redirect (`301`) to it. Without the component, both answer `404`.
- **User name**: your Orrby user name.
- **Password**: a personal API token (**My account** > **API tokens**), never your account's password, which is refused (`401`). [API tokens](teams.md#api-tokens) says what a token can and cannot do. A token with the access **Read only** gives a **read-only calendar**: the devices can read and search, and any write (`PUT`, `DELETE`, `PROPPATCH`) answers `403 token_read_only`, "This API token can only read." Orrby tells the devices it holds no write right, which Apple and Thunderbird use to grey the calendar out (not tried). Revoking the token, or changing your password, ends the sync at the next request (`401`).
- Nobody sees another account's calendar unless it is shared with them: an address with another account's number answers `404`, never `403`, and a calendar shared with you is served under **your** address.

The addresses below it are `…/principals/<id>/` (you), `…/calendars/<id>/` (the home of your calendars), `…/calendars/<id>/events/` and `…/calendars/<id>/reminders/` (the calendar and the list you had before 1.9.0), `…/calendars/<id>/e-<number>/` (any other calendar, yours or shared with you) and `…/calendars/<id>/t-<number>/` (any other list), where `<id>` is your account's number (it does not change when your name does). A client finds them on its own from the address above.

## Clients

| Client | Tried here? | Notes |
| --- | --- | --- |
| vdirsyncer 0.21.0 | Yes | [Below](#vdirsyncer) |
| Python library `caldav` 1.6.0 | Yes | [Below](#the-python-library-caldav) |
| `curl` | Yes | [Below](#from-a-terminal) |
| Apple (iPhone, iPad, Mac) | **No** | [Below](#apple-iphone-ipad-mac) |
| Thunderbird | **No** | [Below](#thunderbird) |
| DAVx⁵ (Android) | **No** | [Below](#android) |
| GNOME (Evolution, GNOME Calendar) | **No** | [Below](#gnome) |

For the four that were not tried, the steps come from the clients' own documentation, and the way each writes an event or a reminder was imitated by sending files written like theirs (Apple's alarms and guests, Google's exceptions, Outlook's Windows zones, Thunderbird's zone names and tasks, tasks.org's tasks without a start): they were all read back byte for byte. If one of these clients behaves otherwise on your side, that is a defect to report.

### Apple (iPhone, iPad, Mac)

Not tried.

- **iPhone and iPad**: **Settings** > **Calendar** > **Accounts** > **Add Account** > **Other** > **Add CalDAV Account**. Server: the host name of Orrby (`files.example.com`), user name, password: the token. The events appear in Calendar and the reminders in Reminders.
- **Mac**: **System Settings** > **Internet Accounts** > **Add Account** > **Add Other Account** > **CalDAV account**. If the host name alone does not work, choose **Advanced** and give the server address, the server path `/api/v1/addons/caldav/`, port 443 and SSL.
- Apple accepts a server given by its name only over **https on port 443**: put Orrby behind a reverse proxy with a certificate first ([Installation](installation.md#behind-a-reverse-proxy)).
- Renaming or recolouring the calendar on the device is accepted and kept (`PROPPATCH` of the name, the colour and the order).

### Thunderbird

Not tried.

**Calendar** > **New Calendar** > **On the Network**, location: the address above, format CalDAV, then your user name. Thunderbird asks for the password: the token. It lists the calendar and the list of reminders; the events show in the calendar and the reminders in the **Tasks** tab. A repeating reminder marked done in Thunderbird is kept as a done occurrence, and Orrby shows the next open one.

### Android

Not tried.

In DAVx⁵: **+** > **Login with URL and user name**, base URL: the address above, user name, password: the token. Tick the calendar and the list of reminders. The reminders show in a tasks app that DAVx⁵ supports (tasks.org, jtx Board), which has to be installed.

### GNOME

Not tried.

In Evolution: **File** > **New** > **Calendar**, type **CalDAV**, URL: the address above, user name; Evolution asks for the token. GNOME Calendar shows the calendars of Evolution's data server.

### vdirsyncer

Tried with vdirsyncer 0.21.0. It copies the calendar and the reminders to a folder of `.ics` files and back (one file per event or reminder). In `~/.config/vdirsyncer/config`, with your token in place of `<token>`:

```ini
[general]
status_path = "~/.vdirsyncer/status/"

[pair orrby_events]
a = "orrby_events_local"
b = "orrby_events_remote"
collections = ["events"]

[storage orrby_events_local]
type = "filesystem"
path = "~/.calendars/orrby/"
fileext = ".ics"

[storage orrby_events_remote]
type = "caldav"
url = "https://<your Orrby>/api/v1/addons/caldav/"
username = "alex"
password = "<token>"
item_types = ["VEVENT"]

[pair orrby_reminders]
a = "orrby_reminders_local"
b = "orrby_reminders_remote"
collections = ["reminders"]

[storage orrby_reminders_local]
type = "filesystem"
path = "~/.calendars/orrby-reminders/"
fileext = ".ics"

[storage orrby_reminders_remote]
type = "caldav"
url = "https://<your Orrby>/api/v1/addons/caldav/"
username = "alex"
password = "<token>"
item_types = ["VTODO"]
```

Then, once, and after each change of the pairs, `yes | vdirsyncer discover` (it asks to create each local folder), and `vdirsyncer sync` whenever you want, or from `cron`. In the trial, the first sync copied the event and the three reminders; a change of the title made in the file went up (the alarm stayed); a second `sync` did nothing. `item_types` matters: without it, vdirsyncer asks the reminders list for events.

`vdirsyncer` prints `warning: Deleting an item with no etag` at each deletion: that is vdirsyncer's own message (the `DELETE` does carry `If-Match`).

### The Python library `caldav`

Tried with `caldav` 1.6.0.

```python
import caldav

client = caldav.DAVClient(
    url="https://<your Orrby>/api/v1/addons/caldav/",
    username="alex",
    password="<token>",
)
principal = client.principal()
for calendar in principal.calendars():
    print(calendar.url, calendar.get_display_name())   # events/ "Calendar" and reminders/ "Reminders"

events = principal.calendar(cal_id="events")
reminders = principal.calendar(cal_id="reminders")
event = events.event_by_uid("lunch-1@example")          # found by the index of the UIDs
todo = reminders.todos()[0]
todo.complete(handle_rrule=True, rrule_mode="safe")
```

What to know:

- **`rrule_mode="thisandfuture"` of `todo.complete` fails** (`KeyError: 'RRULE'`) when the text of the reminder starts with a `VTIMEZONE`, as Apple's do and as those Orrby writes for a reminder with a time. Use `rrule_mode="safe"`, which works (tried), and moves the due date to the next occurrence.
- In `safe` mode, the library works out the next date **from now**, not from the due date, when the rule has no day or month part (every day, every week): a reminder due daily at 09:00 in Paris came back at 15:47 UTC, the time of the call. A reminder with no start date (tasks.org's) gets a start and a time it did not have. Orrby shows exactly what the library wrote.
- **`objects_by_sync_token` works** (tried: the first call gave the event and a token). The library sends `sync-collection` with `Depth: 1`; RFC 6578 says `Depth: 0`, and Orrby takes 1 as 0 (any other depth, `infinity` included, is `400 caldav_bad_depth`).
- The library writes a `CRITICAL` line at its first request ("Expected some valid XML"): Orrby answers the first, unauthenticated request with `401` and a JSON body; it retries with the token and it works.
- It cannot `.load()` an event whose lines were folded in the middle of a UTF-8 character (`UnicodeDecodeError`): Orrby gives such a text back byte for byte, and other clients (vdirsyncer) read it.

### From a terminal

`curl` needs no setup. With a token in `$TOKEN`, a user name `alex` and the number of your account in `<id>` (`PROPFIND` the root to read it):

```sh
B=https://<your Orrby>/api/v1/addons/caldav
curl -i https://<your Orrby>/.well-known/caldav                       # 301, Location: /api/v1/addons/caldav/
curl -u alex:$TOKEN -X PROPFIND -H 'Depth: 0' -H 'Content-Type: application/xml' \
  --data '<propfind xmlns="DAV:"><prop><current-user-principal/></prop></propfind>' $B/   # the principal, with your number
curl -u alex:$TOKEN -X PROPFIND -H 'Depth: 1' $B/calendars/<id>/                           # your two collections
curl -u alex:$TOKEN -T lunch.ics -H 'Content-Type: text/calendar' $B/calendars/<id>/events/lunch.ics   # 201, then 204 on a new send
curl -u alex:$TOKEN $B/calendars/<id>/events/lunch.ics                                      # read it back, byte for byte
curl -u alex:$TOKEN -X DELETE $B/calendars/<id>/events/lunch.ics                            # 204
```

A search by day (the answer lists the events, with their ETags):

```sh
curl -u alex:$TOKEN -X REPORT -H 'Depth: 1' -H 'Content-Type: application/xml' --data '
<C:calendar-query xmlns:C="urn:ietf:params:xml:ns:caldav" xmlns:D="DAV:">
  <D:prop><D:getetag/></D:prop>
  <C:filter><C:comp-filter name="VCALENDAR"><C:comp-filter name="VEVENT">
    <C:time-range start="20261201T000000Z" end="20270101T000000Z"/>
  </C:comp-filter></C:comp-filter></C:filter>
</C:calendar-query>' $B/calendars/<id>/events/
```

What changed since a token (`sync-collection`, `Depth: 0`, or 1 as the Python library sends it; empty token for the first time, then the one the answer gave):

```sh
curl -u alex:$TOKEN -X REPORT -H 'Depth: 0' -H 'Content-Type: application/xml' --data '
<D:sync-collection xmlns:D="DAV:"><D:sync-token/><D:sync-level>1</D:sync-level>
  <D:prop><D:getetag/></D:prop></D:sync-collection>' $B/calendars/<id>/events/
```

An element that was deleted comes back with its address and a `404` status. A token that Orrby does not accept any more (a restore, a calendar erased and added again, a token too old) answers `403 caldav_valid_sync_token`: the client loads everything again, which the apps do on their own.

## What Orrby keeps

**The text a device sends is the text Orrby keeps**, byte for byte: what you read back with `GET` is what was sent, with the same ETag as the `PUT`. Orrby reads the title, the dates, the repeat and the rest from it for its screens, and writes nothing else into it.

- A change made in the web is **merged into the text, line by line**: changing a title changes `SUMMARY`, `DTSTAMP` and `LAST-MODIFIED` and nothing else, so the alarms, the guests, the attachments and every property Orrby does not know stay, and so do `RRULE`, `EXDATE`, `RECURRENCE-ID` and `SEQUENCE`. Changing the description in the web removes `X-ALT-DESC` (Outlook's HTML version), or Outlook would keep showing the old one.
- An event or a reminder made in Orrby has its text **written when a device asks**, from what the web holds.
- What Orrby cannot show is **shown as such, not lost**: an event without a title shows as "Untitled"; a title or a description longer than the screens hold (300 characters, 10,000 bytes) shows cut, in read-only, with "Full text on your device: editable there only"; alarms, guests and the rest show as "Kept for your devices".
- **Export and import** use the same path: an imported file keeps its alarms and guests, and the export gives them back ([Export and import your data](export-import.md)).
- The kept text counts in the 32 MiB of text of each person's calendar and of their reminders.
- **Each write moves a revision**, which the ETags and the tokens carry. A deletion leaves a trace for 90 days (10,000 at most per collection), so a device that was away comes back by the token; one that was away longer loads everything again.
- A `PUT` of the very same text as the one kept answers `204` and writes nothing.
- Two elements with one UID in a file imported (not in a `PUT`) make one: the first is kept and the second is skipped as `duplicate`.

## Repeats

Orrby shows, and the web editor changes, these rules: every few days, weeks, months or years (`INTERVAL`); on several days of the week; on the n-th or the last weekday of the month (`BYDAY=2TU`, `-1FR`, and Outlook's `BYSETPOS` forms of them); on a day of the month; every day of the week from Monday to Friday; until a day or a number of times. `EXDATE` and the occurrences moved or changed by a device (`RECURRENCE-ID`) are respected. Dates go from **1900 to 2999**, so a birthday that starts in 1980 fits.

- **A rule outside this set** (`BYHOUR`, `FREQ=HOURLY`, `BYSETPOS` of another kind, `BYWEEKNO`…) is **kept for the devices**, and **only the first date shows in the web**. The editor is locked on it, says "Repeat set on your device: only the first date shows here.", and offers **Replace the rule**: after a confirmation, the rule you write replaces the device's on all your devices. A page that was open before the device wrote its rule cannot erase it by mistake (`409 calendar_foreign_rule`).
- Asked what falls in a period (`time-range`), Orrby answers **too much rather than too little**: a series it cannot count (such a rule) comes out for any period after its start, and the client sorts it out, unless its `UNTIL` day is over.
- `C:expand`, `C:limit-recurrence-set` and the choice of properties inside `C:calendar-data` are **ignored**: the answer holds the whole text and the client expands the repeats itself. Apple, Thunderbird, DAVx⁵ and vdirsyncer do not ask for `expand`.
- Checked with `recurring-ical-events` 3.8.2: for 16 events with repeats (Apple's, Google's with an exception, Outlook's, Thunderbird's), the list the web gives over six months is the one the library gives from the same text.

## Time zones

The date and the time are kept as written, and the moment is worked out. Orrby reads the zone of an event as follows.

- A `TZID` it knows (Europe/Paris, or `/mozilla.org/20050126_1/America/New_York` as Thunderbird writes it), and Outlook's Windows names ("Romance Standard Time"): read as such.
- A `TZID` it does not know, with its `VTIMEZONE` (Exchange's "Customized Time Zone"): matched to the zone whose changes of the clocks are the same. The event says "Time zone guessed from your device: check it."
- A `TZID` with nothing that matches: read in the zone of your browser, and said so.
- A time with a `Z` (UTC) is the moment itself; a series that repeats follows UTC's clock (below). A **floating time** (no zone) and a **whole day** are read in the **zone of your browser**, which the web page tells Orrby when you save something in the Calendar or the Reminders; before that, UTC. Each element keeps the zone it was read in: changing your browser's zone later does not move what was read before until a device writes it again.
- **A series written in UTC** (since 1.14.0, [#135](https://github.com/quelquun667/orrby/issues/135)): a **repeating** event or reminder whose start has a `Z` (`DTSTART:20270105T233000Z`) repeats at the same UTC time all year, as RFC 5545 says (3.3.5, 3.8.5.3). In a zone with summer time its local time moves by an hour, as it does on the device that wrote it, and an `EXDATE` or a `RECURRENCE-ID` in UTC names the occurrence the device means. Before 1.14.0, Orrby repeated such a series at the same clock time in your zone. An event or a reminder that does not repeat is not concerned: its `Z` is the moment itself. In the Reminders, the series is read from `DUE` (and from `DTSTART` when there is no `DUE`): a `DTSTART` with a zone and a `DUE` in UTC are unrolled in UTC, and the reverse in the zone; Apple and Thunderbird write both with a zone, so this is rare.
- **What the web shows of a series in UTC.** Its form shows the times of your browser, and a note under them says the series follows the UTC time of the device that created it, and that changing its time or its repeat moves it to your local time, on the device too. If you save without changing a time or the repeat, the series stays as it is, in UTC. If you change only its end (the end time, the end date, the last day of the repeat or its number of times), it stays in UTC: no occurrence moves, summer ones included, the last day shown in the form is written as the UTC day of that same last occurrence, and the occurrences you deleted or changed on their own stay as they are. Otherwise, if you change its start time, its start date, the whole-day box or how it repeats (how often, which days), it becomes a series in your zone (`TZID`), except for the repeats below that Orrby cannot read exactly on your clock: it then keeps the same local time all year, and the devices see the change; its last day is then the end of the day shown in the form. A repeat Orrby cannot read exactly on your clock when the series crosses midnight there (monthly, yearly, or a rule written by a device: the first Friday at 23:30 UTC is not always the first Saturday in Paris) stays in UTC when you change only its time, its date or its end, as long as its start stays on the same side of midnight in UTC (in Paris in winter, a start moved from 00:30 to 00:45 stays on the day before in UTC, at 23:45), and its note says it repeats on UTC time; it moves to your zone if you make its repeat again in the form, or if its new start crosses midnight in UTC (from 00:30 to 01:30 in Paris in winter: 00:30 UTC, the same day). When you change its start, the occurrences you deleted or changed on their own go, and the form says how many first, as for any series. The list and the grid always show the moments in your zone.
- **What Orrby reads again when it starts in 1.14.0.** The first start after the update reads again, once, every repeating series written in UTC that Orrby had stored the old way (the Calendar and the Reminders do it, one after the other, before Orrby answers anything, `/healthz` included; some hundreds of series take under a second, and 10,000 took about 7 seconds in a test on a database held in memory, so expect more on a slow disk). The log says `calendar: UTC series read again` and `reminders: UTC series read again`.
  - **Moved**: an exception Orrby wrote in the other season (an occurrence you deleted or moved in Orrby, in UTC) is moved to the occurrence it meant, so the device and Orrby agree. The text changes, so the devices receive the series again, once.
  - **Left as it is, and said in the log** (`an exception of a UTC series was left as written`): a value that is not an occurrence of the old reading or of the new one, a value another exception already names, a weekly series whose UTC day is not its day in your zone, and a series Orrby cannot read. A series Orrby cannot write again is left as it is stored and said in the log (`a UTC series could not be written again, left as stored; it will not be read again`); the other series are still read. A deleted occurrence of these may show again; delete it again.
  - **Not touched**: a time with a zone or no zone, a whole day, and a rule outside the set of [Repeats](#repeats). A repeating reminder written in UTC by a device and marked done in Orrby before 1.14.0, in the other season, may have slipped by an hour, on the device too: set its time again once.
  - A file exported from 1.13.x and imported into a calendar of another zone is moved with the zone of the calendar that receives it, because the file does not say which zone Orrby had used (it has no `X-WR-TIMEZONE`). In a zone far from the first, a deleted occurrence can come back after the import, and the import does not say so in the log: check the series, and delete it again.
  - A database of 1.13.x put back (or the copy taken before the update) is read again at the next start. Going back to 1.13.2 needs that copy: with the image alone, 1.13.2 starts but keeps the Calendar, the Reminders and CalDAV in error (`schema version 6 is newer than this build's 5`). Checked on 2026-12-27 on the real binary: with the copy `orrby-before-component-update-<date>.db` put back as in [Upgrade](upgrade.md#from-1132-to-1140), 1.13.2 gave the values of before the update, and the next update read the series again with the same numbers.
- **A `PUT` that brings back an old `EXDATE`.** A device that sends its text without `If-Match`, with the old `EXDATE` that named nothing for it, brings the occurrence you deleted in Orrby back, in Orrby and on the device (before 1.14.0, the device already showed it). Delete it again. A client that sends `If-Match` gets `412` and reads the series again.
- When an event's zone is not the zone of your browser, its box says it under the times ("New York time (America/New_York)"), because the grid shows it in your zone.

## Reminders

- A reminder is a `VTODO`. Its date comes from `DUE`, or from `DTSTART` when there is no `DUE`. **A date without a time stays a date without a time** (`DUE;VALUE=DATE`, as tasks.org writes it): the list and the form show "No time", and the reminder is late only when its day is over. A device may also write a due date with no start, or a start with no due date.
- **Done**: `STATUS:COMPLETED` or `COMPLETED`; `CANCELLED` counts as done too. `PERCENT-COMPLETE` and `PRIORITY` are kept and not shown.
- **Marking the last occurrence of a series done** writes `COMPLETED` (and `STATUS:COMPLETED`) on the whole series, at the moment of the click; Orrby never writes an `EXDATE` or a `RECURRENCE-ID` in a series of reminders. **A repeating reminder marked done** takes a different path in each app, and Orrby follows each of them:

  | Where | What it writes | What Orrby shows |
  | --- | --- | --- |
  | Orrby (the web) | the due date (and start) moved to the next occurrence; a rule with a number of times becomes a rule with an end day | the next date |
  | Apple Reminders | moves the main reminder, and makes a second one, done, with no rule | the next date, and a done reminder in "Done" |
  | tasks.org, DAVx⁵ | moves the main reminder | the next date |
  | Thunderbird | writes a done occurrence (`RECURRENCE-ID`, `STATUS:COMPLETED`) | the next open occurrence |
  | the Python library | `safe`: as Apple; `thisandfuture`: see [above](#the-python-library-caldav) | the next date |

  Tried: the two modes of the library, and files written like Apple's, Thunderbird's and tasks.org's. **Not tried with the apps themselves.** Orrby does not make Apple's second, done reminder when you mark one done in the web.
- **A reminder with a rule set on a device** keeps its date greyed in the web ("The date stays while the repeat set on your device is in place. Replace the rule first.").

## Refusals

A refusal comes with its RFC 4791 precondition (`D:error` XML body with an `O:code`) so that a client can say why:

| Answer | Code | When |
| --- | --- | --- |
| `401` | | the account's password, a cookie or a Bearer token instead of the token, or a user name that is not the token's |
| `403` | `token_read_only` | a write with a read-only token (the usual JSON body) |
| `403` | `caldav_read_only` | a write to a calendar or a list shared with you to **read** only, with the RFC 3744 precondition `D:need-privileges` naming what is missing: `bind` (a new element), `write-content` (an element that exists), `unbind` (a deletion) |
| `403` | `caldav_not_owner` | a name set by a device on a calendar shared with you, when its sharing changed during the request |
| `403` | `caldav_invalid_data`, `caldav_invalid_object` | not iCalendar; or more than one `VCALENDAR`, a `METHOD`, several UIDs or none, no main component (only changed occurrences: a single-date invitation), more than 1,000 changed occurrences or 20 `VTIMEZONE` |
| `403` | `caldav_wrong_component`, `caldav_wrong_type` | a `VEVENT` sent to the reminders, a `VTODO` to the calendar; a `Content-Type` that is not `text/calendar` |
| `403` | `caldav_uid_conflict`, `caldav_uid_changed` | the UID is already on another element (the answer names it); a `PUT` that would change an element's UID |
| `403` | `caldav_date_out_of_range` | a date before 1900 or after 2999 |
| `403` | `caldav_unsupported_filter`, `caldav_unsupported_collation`, `caldav_too_many_hrefs`, `caldav_valid_sync_token`, `caldav_depth_infinity` | a query Orrby does not answer (see the limits), a `Depth: infinity`, a token to start again from |
| `405` | `caldav_method_not_allowed` | `MKCALENDAR`, `MKCOL`, `MOVE`, `COPY`, `LOCK`, `UNLOCK`, `ACL`, `POST`, with the list of the methods served in `Allow` |
| `412` | `caldav_precondition_failed` | `If-Match` or `If-None-Match` that does not hold |
| `413` | `caldav_resource_too_large` | more than 1 MiB for one element |
| `429` | `rate_limited` | see the limits |
| `503` | `caldav_busy`, `caldav_stopped` | too many heavy requests at once; the Calendar or the Reminders removed during the request |
| `507` | `calendar_too_many`, `reminders_too_many`, `calendar_too_much_text`, `reminders_too_much_text`, `calendar_disk_full`, `reminders_disk_full` | the ceilings of the [Calendar](addons.md#calendar) and the [Reminders](addons.md#reminders), or a full disk |

An event refused by a device stays on the device, with the error: nothing is lost without being said.

## Several calendars and lists, and shared ones

Since 1.9.0 each person may have several calendars and several lists of reminders, and share each one with people or groups, to **read** or to **edit** ([Calendar](addons.md#calendar)). Each is a calendar of its own on the devices.

- **What a device already synced sees**: it keeps its calendar and its list as they were, at the same addresses (`events/`, `reminders/`), with the same tokens and the same ETags: nothing is loaded again. The new calendars, yours or shared, appear next to them: in Apple's apps at the next refresh of the account; in DAVx⁵ after "Refresh the list", then their box ticked; in Thunderbird one by one, each added by hand ("New calendar" > "On the network" lists them).
- **The order**: your calendars first (the one of before 1.9.0 first), then those shared with you, by their owner's name; then your lists, then the lists shared with you. At most 100 calendars and 100 lists, of which 50 of your own; beyond, the last shared ones are left out.
- **The name** of a shared calendar says whose it is: "Family (sam)". A calendar never named shows "Calendar" or "Calendrier", in the language of the person who looks.
- **Read**: the device can read, search and sync; Orrby tells it that it holds only the right to read, which Apple and Thunderbird use to grey the calendar out (not tried), and a write answers `403 caldav_read_only` with `D:need-privileges`. The level is checked before Orrby reads what was sent, so a refusal says nothing of the text.
- **Edit**: the device writes as in its owner's calendar, within its **owner's** ceilings (`507 calendar_too_many` names them). It cannot rename the calendar.
- **Colour and order** set on a device for a shared calendar are yours alone: they go to your view of it, and the owner's stay as they are. A name set on a device is refused (`403` in the answer, the other properties of the same request `424`, nothing kept): only the owner names a calendar. Orrby does not announce the right to change properties on a shared calendar; a device that sets a colour anyway gets it.
- **No button on the device shares a calendar**: sharing, changing a level and hiding a shared calendar are done in the web. A shared calendar that you hide, or that stops being shared with you, or whose component is closed to you, answers `404` at the next request and leaves the list of your calendars: the device removes it, with the changes it had not sent.
- **Moving an event from one calendar to another on Apple's apps** is a `PUT` into the new calendar and a `DELETE` from the old one: the event gets a new number in Orrby, and its links to files stay on the old one, which is deleted. Move an event in the web to keep its links.
- **Not tried**: all of the above on a binary, and on Apple, Thunderbird, DAVx⁵ and GNOME; whether they show a calendar without `D:owner` (a shared one) well.

## Limits

- **1,200 requests per minute and per token**, on the CalDAV address. Beyond, `429 rate_limited` with a `Retry-After` (the seconds left in the minute). A first sync of 10,000 elements in groups of 50 takes about 200 requests: the limit stops an app that loops, not one that works. Tried: of 1,300 `PROPFIND` in a minute, 1,200 were answered and 100 refused.
- **2 heavy requests at a time per account** (a `REPORT`, or a `PROPFIND` that reads a collection, `Depth: 1`). The next one waits up to 30 seconds, then gets `503` with `Retry-After: 5`. A phone and a computer that sync together fit.
- **16 `prop-filter` at most** in a `calendar-query`, and a `text-match` of 1 KiB at most; more is `403 caldav_unsupported_filter`. A `param-filter`, a second `comp-filter` and a `time-range` inside a `prop-filter` are refused too. A search by `UID` (`event_by_uid`) is read from an index; the other `prop-filter` read the text of each candidate.
- **200 properties** at most in one `D:prop`; more is `400`.
- **1,000 addresses** at most in one `calendar-multiget`.
- **1 MiB** at most per element; **1,000** changed occurrences and **20** `VTIMEZONE` at most in one; **256 KiB** at most for one line once unfolded (a longer one is `403 caldav_invalid_data`).
- **Dates from 1900 to 2999.**
- `Depth: infinity` is refused. The answer to a `PROPFIND` of a whole collection is sent as it is read, so a big calendar costs no memory: in the trial of 10,000 weekly series (2 MiB), a `calendar-query` over a year answered in 0.2 s and the `PROPFIND` of the collection in 0.1 s, and the memory did not rise.
- A whole calendar of text counts in the same ceilings as in the web: 10,000 events or reminders and 32 MiB of text per account. An import of 10,000 series took 4.3 s and raised the server's memory by about 90 MiB for a moment: import such a file on a server with room.

## When a component is closed to you

An administrator can limit Calendar, Reminders and Calendar sync to chosen groups and people ([Who can use a component](addons.md#who-can-use-a-component)). Orrby then sends your device no deletion: it refuses it access. Nothing is erased on the device, and nothing on Orrby.

- **Calendar sync closed to you.** Every request with your user name and a token, under `/api/v1/addons/caldav/` (`PROPFIND`, `REPORT`, `GET`, `PUT`, `DELETE`), answers `404` with `{"error":{"code":"addon_not_found","message":"No such component."}}` (`Content-Type: application/json`), the same bytes as when Calendar sync was never added. Without a token it answers `401` with `WWW-Authenticate`, as before, and `/.well-known/caldav` still answers `301`. A device cannot tell whether the component was never added or is closed to you.
- **Calendar sync open, Calendar or Reminders closed.** A `PROPFIND` with `Depth: 1` on your calendars lists only the other collection (`207`): in the trial, only `reminders/`. A request on the path of the closed collection (`GET` of an event, `REPORT` on `events/`) answers `404` with `<O:code>caldav_not_found</O:code>`, the same as a collection that does not exist. With both closed, the list has no collection. A `MKCALENDAR` is refused, as it always is.
- **Opened again**, the device finds everything as it left it: the ETags and the tokens did not change, so nothing is sent or downloaded twice.

What vdirsyncer 0.21.0 prints, in the configuration of [vdirsyncer](#vdirsyncer) above with `collections = ["from a", "from b"]` (the text is the program's, stdout and stderr together; what is typed is not repeated, so the question and what follows share a line; the address is that of the trial). the person is Sam, and the sync worked before Calendar was closed to him:

`vdirsyncer sync`, Calendar closed, exit code 1. Reminders go through, Calendar fails:

```
Syncing sam/reminders
Syncing sam/events
error: Unknown error occurred for sam/events: Not Found
error: Use `-vdebug` to see the full traceback.
```

`vdirsyncer discover`, Calendar closed, answering `n` to the question, exit code 1:

```
Discovering collections for pair sam
sam_local:
  - "events"
  - "reminders"
sam_orrby:
  - "reminders" ("Reminders")
warning: No collection "events" found for storage sam_orrby.
Should vdirsyncer attempt to create it? [y/N]: critical: Unable to find or create collection "events" for storage "sam_orrby". Please create the collection yourself.
```

The same, answering `y`, exit code 1: vdirsyncer tries to create `events` at Orrby, and Orrby refuses (`MKCALENDAR`), so nothing is created:

```
Discovering collections for pair sam
sam_local:
  - "events"
  - "reminders"
sam_orrby:
  - "reminders" ("Reminders")
warning: No collection "events" found for storage sam_orrby.
Should vdirsyncer attempt to create it? [y/N]: error: 405, message='Method Not Allowed', url='http://127.0.0.1:18771/api/v1/addons/caldav/calendars/3/events'
critical: Unable to find or create collection "events" for storage "sam_orrby". Please create the collection yourself.
```

`vdirsyncer sync` with Calendar open again, exit code 0 (no `discover` needed, the list it kept had not changed; nothing is copied):

```
Syncing sam/reminders
Syncing sam/events
```

Calendar sync itself closed to Sam, `vdirsyncer sync`, exit code 1:

```
Syncing sam/events
Syncing sam/reminders
error: Unknown error occurred for sam/events: Not Found
error: Use `-vdebug` to see the full traceback.
error: Unknown error occurred for sam/reminders: Not Found
error: Use `-vdebug` to see the full traceback.
```

The message is vdirsyncer's, and it is not specific: "Not Found" is all it can say. What it means here is that the collection is closed to you or does not exist, and the way out is to ask an administrator for the access. The 8 local `.ics` files (5 events and 3 reminders) had the same SHA-256 before the closing, during, and after the reopening: vdirsyncer erased nothing, and Orrby saw nothing created or lost. After the reopening, `vdirsyncer discover` (answering `y`) finds `events` ("Calendar") and `reminders` ("Reminders") again and saves `collections = ["events", "reminders"]`, and the next two `sync` copy nothing.

Last checked for this section: 2026-12-07, on a binary built from the source of this change (`v1.6.0-30-g3098fb61`), with vdirsyncer 0.21.0 and `curl`. Not tried: Apple (iPhone, iPad, Mac), DAVx⁵ and Thunderbird: what they do with a `404` on a calendar they already know is not known here.

## Behind a reverse proxy

Pass `/.well-known/caldav` to Orrby as well as `/`: on a host that also serves another application (Nextcloud, for instance), that address may go elsewhere. Do not change the path, pass the methods `PROPFIND`, `PROPPATCH`, `REPORT`, `MKCALENDAR`, `OPTIONS`, `PUT` and `DELETE` and the headers `Authorization`, `Depth`, `If-Match` and `If-None-Match` as they are, and accept a body of 1 MiB or more. The examples of [Installation](installation.md#behind-a-reverse-proxy) do. Tried on 2026-12-07 with `nginx:alpine` and `caddy:2-alpine` in front of the 1.6.0 image, their examples copied with only the host and the port changed, in plain http: through each, `/.well-known/caldav` answered `301` (to `GET` and to `PROPFIND`), `PROPFIND` and `REPORT` answered `207`, a `PUT` of 1 MiB answered `201` and came back byte for byte, a `PUT` of 1 MiB and one byte got Orrby's own `413 caldav_resource_too_large`, and vdirsyncer made a whole round through Caddy (a first sync, a change on each side, a second sync that did nothing).

## After a restore, a roll back or a volume put back

A device keeps an ETag and a token that carry Orrby's **sync generation**. After a restore of a whole backup at the setup, Orrby draws a new one and every device loads its calendars again (read from the code and its tests, not run here). Two cases come back to an older database without a restore, and Orrby cannot always tell:

- A **roll back** ([Upgrade and roll back](upgrade.md#roll-back)), or a **volume put back while the files are on S3**: at start, Orrby sees that the storage was last swept by another database and draws a new generation by itself, once. The log has the line `calendar sync: the database is older than the storage (a copy put back): a new sync generation, devices load their calendars again` (level `WARN`, next to `orphan sweep held`). Tried, on 2026-12-07 with vdirsyncer 0.21.0 too, after a roll back from 1.6.0 to 1.5.0 and back: the events and reminders made on its side after the update were deleted from it (Orrby no longer had them), and the others came back as Orrby had them, except a title changed on its side after the update, which stayed changed on its side only: vdirsyncer reloads an element only when its text differs from the one it last read. Calendar sync and the tokens created after the update are gone with the roll back: add it again and use a token that exists.
- A **whole volume put back with the files on local storage** ([Restore the volume](backup-restore.md#restore-the-volume)): the database and the marker come back together, and nothing can see it. Run `orrby sync renew` once, on the server, after the restart. Orrby must be running (the command asks it through its local socket). Tried:

  ```sh
  docker exec orrby orrby sync renew            # Docker
  orrby sync renew                              # binary and systemd: as the user Orrby runs as, with the same ORRBY_DATA_DIR
  ```

  It prints "Done: every phone and computer that syncs its calendars loads them again at its next sync." and logs `calendar sync: a new sync generation, devices load their calendars again`. A device that did not reload would keep an ETag for an old state and could write over a newer element.

Last checked for this section: 2026-12-07.
