import type { DeviceFields, RuleInput } from '../shared/repeat';
import type {
	AccessLevel,
	OwnerRef,
	SharesPreview,
	SharesRequest,
	SharesResponse
} from '../shared/sharing';

/*
 * The API contract of the Calendar addon (internal/addons/calendar), served
 * under /api/v1/addons/calendar/ once an admin has added it, behind a session.
 *
 * Each account has its calendars (1.9.0: several, 50 at most), each shared
 * with accounts and groups to read (`read`) or to edit (`edit`); its owner
 * alone renames, shares, links, exports and deletes it (`owner`). A calendar
 * or an event the caller may not see answers 404 `not_found`, exactly as one
 * that does not exist, administrators included; one the caller sees but may
 * not change answers 403 `calendar_read_only` (a write below `edit`) or
 * `calendar_not_owner` (an owner's action). The details panel of a file lists
 * the events of every calendar the caller sees linked to it.
 *
 * Time: a start and an end are kept as the person wrote them on their wall
 * clock (`date`, `time`) with the IANA time zone of their browser (`tz`), and
 * the server works out the moments (`startAt`, `endAt`, UTC). A repeating
 * event stays at the same local time across a change of the clocks. An event
 * over whole days (`allDay`) has its first and last days in `start` and `end`
 * (time "00:00"); its moments run from the midnight that starts the first day
 * to the one that ends the last. Years 1900 to 2999; an event lasts a year
 * and a day at most.
 *
 * A repeating event: each occurrence has a key, its start on the wall clock as
 * the series makes it ("2026-10-29T09:00", `occurrence`). PATCH and DELETE with
 * `?occurrence=` change or delete that one alone ("this one"); without, the
 * whole event ("all"). Changing the start or the repeat of the whole event
 * drops the occurrences changed on their own; a new title, place or end keeps
 * them.
 *
 * Errors (ApiErrorBody of api/types.ts):
 *  - `bad_request` (400): a malformed body or query, an unknown field, a
 *    window over 120 days;
 *  - `not_found` (404): no such event, occurrence, node or link, or one the
 *    caller may not see;
 *  - `calendar_too_many_links` (409), `calendar_too_many` (409: 10,000 events),
 *    `calendar_too_many_exceptions` (409: 1,000 occurrences changed in one
 *    series), `calendar_too_much_text` (409: 32 MiB of text);
 *  - `calendar_body_too_large` (413), `calendar_disk_full` (507);
 *  - `validation` (422) with `fields`: `title` (required, too_long, invalid),
 *    `place` (too_long, invalid), `description` (too_long: 10,000 bytes),
 *    `colour` (invalid), `start` (required, invalid), `end` (required, invalid,
 *    before_start, too_long), `tz` (required, invalid), `repeat` (invalid,
 *    not_for_one: a repeat sent with `?occurrence=`), `until` (invalid,
 *    before_start: before the first day, not_for_one).
 *
 * Routes (paths under /api/v1/addons/calendar):
 *  GET    /occurrences?from=&to=&limit=   occurrences   OccurrenceList
 *  GET    /events?node=&limit=            linkedEvents  EventList (the caller's events linked to a node)
 *  POST   /events                         createEvent   201 CalendarEvent
 *  GET    /events/{id}[?occurrence=]      getEvent      CalendarEvent (with its description)
 *  PATCH  /events/{id}[?occurrence=]      updateEvent   CalendarEvent
 *  DELETE /events/{id}[?occurrence=]      deleteEvent   204 (the whole event: its links go too)
 *  GET    /events/{id}/links              eventLinks    EventLinks
 *  PUT    /events/{id}/links/{node}       linkEvent     204
 *  DELETE /events/{id}/links/{link}       unlinkEvent   204
 *  GET    /search?q=&limit=               searchEvents  EventList
 *
 * From 1.9.0 (the calendars; `cid` a calendar's id):
 *  GET    /calendars                      calendars             CalendarsResponse (mine first, then shared with me)
 *  POST   /calendars                      createCalendar        201 CalendarInfo
 *  PATCH  /calendars/{cid}                updateCalendar        CalendarInfo (owner)
 *  DELETE /calendars/{cid}                deleteCalendar        204 (owner; 409 calendar_last)
 *  PUT    /calendars/{cid}/view           setCalendarView       CalendarInfo (read)
 *  GET    /calendars/{cid}/shares         calendarShares        SharesResponse (owner)
 *  PUT    /calendars/{cid}/shares         setCalendarShares     SharesResponse (owner)
 *  GET    /calendars/{cid}/shares/preview previewCalendarShares SharesPreview (owner, administrators only)
 *  GET    /calendars/{cid}/export         exportCalendar        text/calendar (owner)
 *  POST   /calendars/{cid}/import/{merge,replace}               ImportResult (owner)
 * `GET /occurrences` takes `&calendars=<id>,<id>` (50 at most); `POST /events`
 * and `PATCH /events/{id}` take `calendarId`. The export, the shares and the
 * preview refuse every API token (403).
 */

/**
 * From 1.6.0 (#68): 409 `calendar_foreign_rule` (`rule` or `repeat` changed
 * over a device's rule without `replaceRule`), 409 `calendar_truncated`
 * (`error.field`: a field cut to its column changed), and 422 `validation`
 * on the fields of `RepeatField` (`rule` and `repeat` together:
 * `rule` `conflict`).
 */
export type CalendarSyncErrorCode = 'calendar_foreign_rule' | 'calendar_truncated';

export type Repeat = 'none' | 'daily' | 'weekly' | 'monthly' | 'yearly';

export type Colour = 'teal' | 'blue' | 'green' | 'amber' | 'red' | 'violet' | 'grey';

/** The error codes of 1.9.0 (the calendars and their shares). */
export type CalendarsErrorCode =
	/** 409, in someone else's calendar: its owner's limit, named in `details.owner` (ErrorDetails). */
	| 'calendar_too_many'
	| 'calendar_too_much_text'
	| 'calendar_not_owner'
	| 'calendar_read_only'
	| 'calendar_too_many_calendars'
	| 'calendar_last'
	| 'calendar_too_many_shown'
	| 'calendar_uid_conflict';

/** A calendar the caller sees (1.9.0). */
export interface CalendarInfo {
	/** A random integer below 2^53, as a string. */
	id: string;
	/** "" for the calendar of before 1.9.0 that was never named: the app shows "Calendar". */
	name: string;
	legacy: boolean;
	/** The calendar's colour (set by its owner). */
	colour: Colour;
	level: AccessLevel;
	/** null for one's own. */
	owner: OwnerRef | null;
	/** The caller's own choices (views). */
	hidden: boolean;
	/** The caller's own colour; null: the calendar's. */
	myColour: Colour | null;
	ordering: number;
	/** Entries of its share; only for the owner (0 otherwise). */
	shared: number;
}
export interface CalendarsResponse {
	calendars: CalendarInfo[];
}
export interface CalendarInput {
	name?: string;
	colour?: Colour;
	ordering?: number;
}
export interface CalendarViewInput {
	hidden?: boolean;
	colour?: Colour | null;
	ordering?: number;
}
export interface WallClock {
	/** "2026-11-20". */
	date: string;
	/** "09:00", 24-hour; "00:00" over whole days. */
	time: string;
}

export interface CalendarEvent extends DeviceFields {
	/** A random integer below 2^53, as a string. */
	id: string;
	/** The key of one occurrence of a repeating event; null otherwise. */
	occurrence: string | null;
	title: string;
	place: string;
	/** Only from getEvent, createEvent and updateEvent. */
	description?: string;
	/** null: the colour of the calendar, for the caller. */
	colour: Colour | null;
	/** The calendar the event is in (1.9.0). */
	calendarId: string;
	/** What the caller may do with it. */
	level: AccessLevel;
	allDay: boolean;
	start: WallClock;
	end: WallClock;
	tz: string;
	startAt: string;
	endAt: string;
	repeat: Repeat;
	/** The last day of a repeating event, included ("2026-06-30"); null without end. */
	until: string | null;
	/** An occurrence changed on its own. */
	moved: boolean;
	/**
	 * Only from getEvent, createEvent and updateEvent of a repeating event: how
	 * many of its occurrences were changed or deleted on their own. Saving "all"
	 * with another start, all-day or repeat drops them.
	 */
	exceptions?: number;
	created: string;
	updated: string;
}

export interface OccurrenceList {
	occurrences: CalendarEvent[];
	/** More occurrences than the limit. */
	more: boolean;
}

export interface EventList {
	events: CalendarEvent[];
}

export interface EventInput extends RuleInput {
	title?: string;
	place?: string;
	description?: string;
	/** null: the colour of the calendar. */
	colour?: Colour | null;
	/** The calendar to put the event in (a change moves it, within the owner's calendars). */
	calendarId?: string;
	allDay?: boolean;
	start?: WallClock;
	end?: WallClock;
	tz?: string;
	/** The browser's zone, sent apart from `tz`: the zone of the floating times a device writes next. */
	homeTz?: string;
	/** Not with an occurrence. */
	repeat?: Repeat;
	/** The last day of a repeating event ("2026-06-30"); "" takes it away. Not with an occurrence. */
	until?: string;
}

export interface EventLink {
	linkId: number;
	state: 'live' | 'trashed' | 'gone' | 'unavailable';
	nodeId: string | null;
	name: string | null;
	path: string | null;
	isDir: boolean | null;
}

export interface CalendarApi {
	/** `calendars`: the ids of the calendars to read (50 at most); absent, those shown. */
	occurrences(from: string, to: string, calendars?: string[]): Promise<OccurrenceList>;
	linkedEvents(nodeId: string): Promise<EventList>;
	createEvent(input: EventInput): Promise<CalendarEvent>;
	getEvent(id: string, occurrence?: string | null): Promise<CalendarEvent>;
	updateEvent(id: string, input: EventInput, occurrence?: string | null): Promise<CalendarEvent>;
	deleteEvent(id: string, occurrence?: string | null): Promise<void>;
	eventLinks(id: string): Promise<{ links: EventLink[] }>;
	linkEvent(id: string, nodeId: string): Promise<void>;
	unlinkEvent(id: string, linkId: number): Promise<void>;
	searchEvents(q: string, limit?: number): Promise<EventList>;
	/** 1.9.0: the calendars of the caller, and everything done to them. */
	calendars(): Promise<CalendarsResponse>;
	createCalendar(input: CalendarInput): Promise<CalendarInfo>;
	updateCalendar(id: string, input: CalendarInput): Promise<CalendarInfo>;
	deleteCalendar(id: string): Promise<void>;
	setCalendarView(id: string, input: CalendarViewInput): Promise<CalendarInfo>;
	calendarShares(id: string): Promise<SharesResponse>;
	setCalendarShares(id: string, request: SharesRequest): Promise<SharesResponse>;
	previewCalendarShares(id: string, user: number[], group: number[]): Promise<SharesPreview>;
	/** The calendar as an iCalendar file. */
	exportCalendar(id: string): Promise<Blob>;
}
