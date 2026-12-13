import type { DeviceFields, RuleInput } from '../shared/repeat';
import type {
	AccessLevel,
	OwnerRef,
	SharesPreview,
	SharesRequest,
	SharesResponse
} from '../shared/sharing';

/*
 * The API contract of the Reminders addon (internal/addons/reminders), served
 * under /api/v1/addons/reminders/ once an admin has added it, behind a session.
 *
 * A reminder is private to its author: every route that names a reminder of
 * another account answers 404 `not_found`, exactly as for one that does not
 * exist, administrators included.
 *
 * Time: a due date is kept as the person wrote it on their wall clock (`date`,
 * `time`) with the IANA time zone of their browser when they set it (`tz`),
 * and the server works out the moment it falls on (`dueAt`, UTC). "Every day
 * at 9:00" stays at 9:00 across a change of the clocks. A time skipped when
 * the clocks go forward reads an hour later; a time that happens twice is the
 * first of the two. Years 2000 to 2999.
 *
 * Errors (ApiErrorBody of api/types.ts):
 *  - `bad_request` (400): a malformed body or query, an unknown field;
 *  - `not_found` (404): no such reminder, node or link, or one the caller
 *    may not see;
 *  - `reminders_too_many_links` (409): 1000 links to items that exist;
 *  - `reminders_too_many` (409): the account has 10,000 reminders (creation);
 *  - `reminders_too_much_text` (409): the titles and notes of the account
 *    hold 32 MiB (creation, or a change that makes the text grow);
 *  - `reminders_body_too_large` (413): a request over about 68 KiB;
 *  - `reminders_disk_full` (507): the disk of the server is short of room;
 *  - `validation` (422) with `fields`: `title` (required, too_long: 300
 *    characters, invalid: a control or invisible format character), `note`
 *    (too_long: 10,000 bytes, invalid), `due` (invalid: no such date or time),
 *    `tz` (invalid: not an IANA zone), `repeat` (invalid, needs_date: a repeat
 *    without a due date);
 *  - `addon_not_found` (404), `addon_in_error` (503): from the core.
 *
 * Routes (paths under /api/v1/addons/reminders):
 *  GET    /reminders                   listReminders    ReminderList
 *  POST   /reminders                   createReminder   201 Reminder
 *  GET    /reminders/{id}              getReminder      Reminder
 *  PATCH  /reminders/{id}              updateReminder   Reminder
 *  DELETE /reminders/{id}              deleteReminder   204 (its links go too)
 *  GET    /reminders/{id}/links        reminderLinks    ReminderLinks
 *  PUT    /reminders/{id}/links/{node} linkReminder     204 (404 when the caller may not read the node)
 *  DELETE /reminders/{id}/links/{link} unlinkReminder   204
 *  GET    /search?q=&limit=            searchReminders  ReminderList (each with an excerpt around the match)
 *  GET    /summary?until=&listId=      summary          ReminderSummary (one list with listId, 1.9.0)
 *
 * From 1.9.0 (the lists of reminders, shared as the Calendar's calendars;
 * `lid` a list's id; the views `todo`, `today`, `scheduled`, `done` keep the
 * word "list"):
 *  GET    /lists                       lists             ListsResponse (mine first, then shared with me)
 *  POST   /lists                       createList        201 ReminderListInfo
 *  PATCH  /lists/{lid}                 updateList        ReminderListInfo (owner)
 *  DELETE /lists/{lid}                 deleteList        204 (owner; 409 reminders_list_last)
 *  PUT    /lists/{lid}/view            setListView       ReminderListInfo (read)
 *  GET    /lists/{lid}/shares          listShares        SharesResponse (owner)
 *  PUT    /lists/{lid}/shares          setListShares     SharesResponse (owner)
 *  GET    /lists/{lid}/shares/preview  previewListShares SharesPreview (owner, administrators only)
 *  GET    /lists/{lid}/export          exportList        text/calendar (owner)
 *  POST   /lists/{lid}/import/{merge,replace}            ImportResult (owner)
 * `GET /reminders` takes `listId=`; `POST /reminders` and `PATCH
 * /reminders/{id}` take `listId`. The export, the shares and the preview
 * refuse every API token (403).
 */

/** A random integer below 2^53, as a string. */
export type ReminderId = string;

/**
 * From 1.6.0 (#68): 409 `reminders_foreign_rule`, 409 `reminders_truncated`
 * (`error.field`), and 422 `validation` on the fields of `RepeatField`; a
 * `rule` needs a due date (`needs_date`).
 */
export type RemindersSyncErrorCode = 'reminders_foreign_rule' | 'reminders_truncated';

export type Repeat = 'none' | 'daily' | 'weekly' | 'monthly' | 'yearly';

export interface Due {
	/** "2026-11-20". */
	date: string;
	/** "09:00", 24-hour; null for a date without a time (`dueAt` is then the start of its day in `tz`). */
	time: string | null;
	/** IANA zone, "Europe/Paris". */
	tz: string;
}

export interface Reminder extends DeviceFields {
	id: ReminderId;
	title: string;
	/** The whole note (plain text, at most 10,000 bytes), on a single reminder. */
	note?: string;
	/** The note on one line, at most 160 characters, in a listing or a search. */
	excerpt?: string;
	due: Due | null;
	/** The moment, ISO 8601 UTC; null without a date. */
	dueAt: string | null;
	repeat: Repeat;
	/**
	 * Done. A repeating reminder marked done is not: it moves to its next time
	 * to come (the first after now) and stays to do.
	 */
	done: boolean;
	doneAt: string | null;
	/** The list the reminder is in (1.9.0). */
	listId: string;
	/** What the caller may do with it. */
	level: AccessLevel;
	created: string;
	updated: string;
}

/** POST takes `title` (required) and any other; PATCH any of them. `due: null` removes the date. */
export interface ReminderInput extends RuleInput {
	title?: string;
	note?: string;
	due?: Due | null;
	/** The browser's zone, sent apart from `due.tz`: the zone of the floating times a device writes next. */
	homeTz?: string;
	repeat?: Repeat;
	done?: boolean;
	/** The list to put the reminder in (a change moves it, within the owner's lists). */
	listId?: string;
}

/**
 * The lists: `todo` (not done), `today` (not done, due before `until`: overdue
 * ones included), `scheduled` (not done, with a date), `done`.
 */
export type ReminderListName = 'todo' | 'today' | 'scheduled' | 'done';

/**
 * GET /reminders. `list` defaults to `todo`; `until` (ISO 8601, the end of the
 * person's day) is required for `today`. `sort`: `due` (no date last; the
 * default), `created`, `title`, `done` (the default of `done`); `order` asc or
 * desc (desc by default for `created` and `done`). `node`: only the reminders
 * linked to that file or folder (404 when the caller may not read it).
 * `limit` 200 by default, 1 to 500; `more` says there are others.
 */
/** The error codes of 1.9.0 (the lists and their shares). */
export type ListsErrorCode =
	/** 409, in someone else's list: its owner's limit, named in `details.owner` (ErrorDetails). */
	| 'reminders_too_many'
	| 'reminders_too_much_text'
	| 'reminders_not_owner'
	| 'reminders_read_only'
	| 'reminders_too_many_lists'
	| 'reminders_list_last'
	| 'reminders_too_many_shown'
	| 'reminders_uid_conflict';

/** The palette of a list (the Calendar's colours, 1.9.0). */
export type ListColour = 'teal' | 'blue' | 'green' | 'amber' | 'red' | 'violet' | 'grey';

/** A list of reminders the caller sees (1.9.0): as CalendarInfo. */
export interface ReminderListInfo {
	/** A random integer below 2^53, as a string. */
	id: string;
	/** "" for the list of before 1.9.0 that was never named: the app shows "Reminders". */
	name: string;
	legacy: boolean;
	colour: ListColour;
	level: AccessLevel;
	/** null for one's own. */
	owner: OwnerRef | null;
	hidden: boolean;
	/** The caller's own colour; null: the list's. */
	myColour: ListColour | null;
	ordering: number;
	/** Entries of its share; only for the owner (0 otherwise). */
	shared: number;
}
export interface ListsResponse {
	lists: ReminderListInfo[];
}
export interface ListInput {
	name?: string;
	colour?: ListColour;
	ordering?: number;
}
export interface ListViewInput {
	hidden?: boolean;
	colour?: ListColour | null;
	ordering?: number;
}
export interface ReminderListQuery {
	/** 1.9.0: one list the caller sees; absent, every list shown. */
	listId?: string;
	list?: ReminderListName;
	until?: string;
	sort?: 'due' | 'created' | 'title' | 'done';
	order?: 'asc' | 'desc';
	node?: string;
	limit?: number;
}

export interface ReminderList {
	reminders: Reminder[];
	more: boolean;
}

/** GET /summary?until=&listId=: `overdue` is due now or before, not done (the sidebar badge).
 * With listId, the counts are of that list alone (404 for a list the caller does not see). */
export interface ReminderSummary {
	overdue: number;
	today: number;
	todo: number;
	scheduled: number;
	done: number;
}

export interface ReminderLink {
	linkId: number;
	state: 'live' | 'trashed' | 'gone' | 'unavailable';
	nodeId: string | null;
	name: string | null;
	path: string | null;
	isDir: boolean | null;
}

export interface ReminderLinks {
	links: ReminderLink[];
}

export interface RemindersApi {
	listReminders(query?: ReminderListQuery): Promise<ReminderList>;
	createReminder(input: ReminderInput): Promise<Reminder>;
	getReminder(id: ReminderId): Promise<Reminder>;
	updateReminder(id: ReminderId, input: ReminderInput): Promise<Reminder>;
	deleteReminder(id: ReminderId): Promise<void>;
	reminderLinks(id: ReminderId): Promise<ReminderLinks>;
	linkReminder(id: ReminderId, nodeId: string): Promise<void>;
	unlinkReminder(id: ReminderId, linkId: number): Promise<void>;
	searchReminders(q: string, limit?: number): Promise<ReminderList>;
	summary(until?: string, listId?: string): Promise<ReminderSummary>;
	/** 1.9.0: the lists of the caller, and everything done to them. */
	lists(): Promise<ListsResponse>;
	createList(input: ListInput): Promise<ReminderListInfo>;
	updateList(id: string, input: ListInput): Promise<ReminderListInfo>;
	deleteList(id: string): Promise<void>;
	setListView(id: string, input: ListViewInput): Promise<ReminderListInfo>;
	listShares(id: string): Promise<SharesResponse>;
	setListShares(id: string, request: SharesRequest): Promise<SharesResponse>;
	previewListShares(id: string, user: number[], group: number[]): Promise<SharesPreview>;
	/** The list as an iCalendar file. */
	exportList(id: string): Promise<Blob>;
}
