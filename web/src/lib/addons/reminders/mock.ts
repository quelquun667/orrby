/*
 * The in-memory Reminders API (types.ts) for `npm run dev:mock` and the
 * tests: Alex's reminders, with the rules of the server that the screens
 * rely on (lists, sorts, summary, search, done and repeat, 404 for what does
 * not exist). Due dates are read as UTC wall clocks: the mock does not carry
 * time zones. Fictional data only.
 */
import { ApiError } from '#lib/api/client.ts';
import type { ErrorCode, FieldErrors } from '#lib/api/types.ts';
import { checkRule, ruleFromRepeat } from '../shared/repeat.ts';
import { fold } from './view.ts';
import type {
	Due,
	Reminder,
	ReminderInput,
	ReminderLink,
	ReminderListQuery,
	RemindersApi
} from './types';

const at = (due: Due) => new Date(`${due.date}T${due.time}:00Z`).toISOString();

function daysIn(y: number, m: number) {
	return new Date(Date.UTC(y, m + 1, 0)).getUTCDate();
}

/** The next occurrence after `due` (the server's NextCivil, without zones). */
export function nextDue(due: Due, repeat: Reminder['repeat'], anchorDay: number): Due {
	const [y, m, d] = due.date.split('-').map(Number);
	let next: Date;
	if (repeat === 'daily') next = new Date(Date.UTC(y, m - 1, d + 1));
	else if (repeat === 'weekly') next = new Date(Date.UTC(y, m - 1, d + 7));
	else if (repeat === 'monthly') {
		const ny = m === 12 ? y + 1 : y;
		const nm = m === 12 ? 0 : m;
		next = new Date(Date.UTC(ny, nm, Math.min(anchorDay, daysIn(ny, nm))));
	} else if (repeat === 'yearly')
		next = new Date(Date.UTC(y + 1, m - 1, Math.min(anchorDay, daysIn(y + 1, m - 1))));
	else return due;
	return { ...due, date: next.toISOString().slice(0, 10) };
}

interface Row extends Reminder {
	owner: string;
	anchorDay: number;
}

export interface MockOptions {
	/** The clock of the mock; the real time by default. */
	now?: () => Date;
	/** Starts empty instead of with Alex's reminders. */
	empty?: boolean;
}

export function createMockRemindersApi(options: MockOptions = {}): RemindersApi & {
	/** Tests only: the links of each reminder. */
	links: Map<string, ReminderLink[]>;
} {
	const now = options.now ?? (() => new Date());
	const rows: Row[] = [];
	const links = new Map<string, ReminderLink[]>();
	let nextId = 1000;
	let nextLink = 1;

	const stamp = () => now().toISOString();
	function make(input: ReminderInput): Row {
		const due = input.due ?? null;
		const rule =
			input.rule !== undefined
				? input.rule
				: ruleFromRepeat(input.repeat ?? 'none', null, due?.date ?? '');
		return {
			id: String(nextId++),
			owner: 'alex',
			title: input.title ?? '',
			note: input.note ?? '',
			due,
			dueAt: due ? at(due) : null,
			repeat: rule?.freq ?? input.repeat ?? 'none',
			// What the server says of where the reminder comes from (#68).
			rule,
			ruleForeign: null,
			untitled: false,
			truncated: [],
			kept: [],
			zone: 'known',
			floating: false,
			done: false,
			doneAt: null,
			created: stamp(),
			updated: stamp(),
			anchorDay: due ? Number(due.date.slice(8)) : 0
		};
	}
	if (!options.empty) {
		const day = (offset: number) => {
			const d = new Date(now().getTime() + offset * 86400000);
			return d.toISOString().slice(0, 10);
		};
		const seed: ReminderInput[] = [
			{ title: 'Renouveler le passeport', due: { date: day(-2), time: '09:00', tz: 'UTC' } },
			{
				title: 'Arroser les plantes',
				due: { date: day(0), time: '23:00', tz: 'UTC' },
				repeat: 'weekly'
			},
			{
				title: 'Relire le plan du projet',
				note: 'Chapitre 3 surtout',
				due: { date: day(3), time: '14:00', tz: 'UTC' }
			},
			{ title: 'Acheter du pain' }
		];
		for (const input of seed) rows.push(make(input));
		// Sent by a phone: a rule Orrby does not edit, a title it cut, alarms it keeps.
		const phone = make({
			title: 'Bilan trimestriel',
			due: { date: day(5), time: '10:00', tz: 'UTC' }
		});
		phone.ruleForeign = 'FREQ=MONTHLY;BYDAY=MO,TU;BYSETPOS=1';
		phone.kept = ['alarms'];
		phone.truncated = ['title'];
		rows.push(phone);
		const nameless = make({ due: { date: day(1), time: '08:30', tz: 'UTC' } });
		nameless.untitled = true;
		rows.push(nameless);
	}

	const notFound = () => new ApiError(404, 'not_found', 'not found');
	function find(id: string): Row {
		const row = rows.find((r) => r.id === id);
		if (!row) throw notFound();
		return row;
	}
	const out = (r: Row, full: boolean): Reminder => {
		const { note, ...rest } = r;
		const pub = { ...rest } as Partial<Row>;
		delete pub.owner;
		delete pub.anchorDay;
		return (
			full ? { ...pub, note } : { ...pub, excerpt: (note ?? '').slice(0, 160) }
		) as Reminder;
	};

	function check(input: ReminderInput, create: boolean) {
		const fields: FieldErrors = {};
		if (input.title !== undefined) input.title = input.title.trim();
		if ((create && !input.title) || input.title === '') fields.title = 'required';
		else if ((input.title ?? '').length > 300) fields.title = 'too_long';
		if (input.note !== undefined && new TextEncoder().encode(input.note).length > 10000)
			fields.note = 'too_long';
		if (Object.keys(fields).length > 0)
			throw new ApiError(422, 'validation', 'invalid fields', { fields });
	}

	function apply(row: Row, input: ReminderInput) {
		if (input.title !== undefined) row.title = input.title;
		if (input.note !== undefined) row.note = input.note;
		if (input.due !== undefined) {
			row.due = input.due;
			row.dueAt = input.due ? at(input.due) : null;
			row.anchorDay = input.due ? Number(input.due.date.slice(8)) : 0;
		}
		if (input.rule !== undefined) {
			if (row.ruleForeign && !input.replaceRule)
				throw new ApiError(
					409,
					'reminders_foreign_rule' as ErrorCode,
					'the rule is the device’s'
				);
			const fields: FieldErrors = input.rule
				? (checkRule(input.rule, row.due?.date ?? '') as FieldErrors)
				: {};
			if (Object.keys(fields).length > 0)
				throw new ApiError(422, 'validation', 'invalid fields', { fields });
			row.rule = input.rule;
			row.repeat = input.rule?.freq ?? 'none';
			if (input.replaceRule) row.ruleForeign = null;
		} else if (input.repeat !== undefined) {
			row.repeat = input.repeat;
			row.rule = ruleFromRepeat(input.repeat, null, row.due?.date ?? '');
		}
		if (row.due === null && row.repeat !== 'none')
			throw new ApiError(422, 'validation', 'invalid fields', {
				fields: { repeat: 'needs_date' }
			});
		if (input.done === false) {
			row.done = false;
			row.doneAt = null;
		} else if (input.done && !row.done) {
			if (row.repeat !== 'none' && row.due) {
				let due = nextDue(row.due, row.repeat, row.anchorDay);
				while (Date.parse(at(due)) <= now().getTime())
					due = nextDue(due, row.repeat, row.anchorDay);
				row.due = due;
				row.dueAt = at(due);
			} else {
				row.done = true;
				row.doneAt = stamp();
			}
		}
		row.updated = stamp();
	}

	function sorted(list: Row[], q: ReminderListQuery): Row[] {
		const sort = q.sort ?? (q.list === 'done' ? 'done' : 'due');
		const desc = q.order ? q.order === 'desc' : sort === 'created' || sort === 'done';
		const value = (r: Row): string | number | null =>
			sort === 'due'
				? r.dueAt && Date.parse(r.dueAt)
				: sort === 'created'
					? Date.parse(r.created)
					: sort === 'done'
						? r.doneAt && Date.parse(r.doneAt)
						: r.title.toLowerCase();
		return [...list].sort((a, b) => {
			const x = value(a);
			const y = value(b);
			if (x === null || y === null) return x === y ? 0 : x === null ? 1 : -1;
			const c = x < y ? -1 : x > y ? 1 : Number(a.id) - Number(b.id);
			return desc ? -c : c;
		});
	}

	return {
		links,
		async listReminders(q = {}) {
			const until = q.until ? Date.parse(q.until) : now().getTime();
			let list = rows.filter((r) => {
				switch (q.list ?? 'todo') {
					case 'todo':
						return !r.done;
					case 'today':
						return !r.done && r.dueAt !== null && Date.parse(r.dueAt) < until;
					case 'scheduled':
						return !r.done && r.dueAt !== null;
					case 'done':
						return r.done;
				}
			});
			if (q.node)
				list = list.filter((r) => (links.get(r.id) ?? []).some((l) => l.nodeId === q.node));
			const limit = q.limit ?? 200;
			const all = sorted(list, q);
			return {
				reminders: all.slice(0, limit).map((r) => out(r, false)),
				more: all.length > limit
			};
		},
		async createReminder(input) {
			check(input, true);
			const row = make(input);
			if (row.due === null && row.repeat !== 'none')
				throw new ApiError(422, 'validation', 'invalid fields', {
					fields: { repeat: 'needs_date' }
				});
			rows.push(row);
			return out(row, true);
		},
		async getReminder(id) {
			return out(find(id), true);
		},
		async updateReminder(id, input) {
			check(input, false);
			const row = find(id);
			const copy = { ...row };
			apply(copy, input);
			Object.assign(row, copy);
			return out(row, true);
		},
		async deleteReminder(id) {
			find(id);
			rows.splice(
				rows.findIndex((r) => r.id === id),
				1
			);
			links.delete(id);
		},
		async reminderLinks(id) {
			find(id);
			return { links: links.get(id) ?? [] };
		},
		async linkReminder(id, nodeId) {
			find(id);
			const list = links.get(id) ?? [];
			if (!list.some((l) => l.nodeId === nodeId))
				list.push({
					linkId: nextLink++,
					state: 'live',
					nodeId,
					name: nodeId,
					path: `/${nodeId}`,
					isDir: false
				});
			links.set(id, list);
		},
		async unlinkReminder(id, linkId) {
			find(id);
			links.set(
				id,
				(links.get(id) ?? []).filter((l) => l.linkId !== linkId)
			);
		},
		async searchReminders(q, limit = 20) {
			const words = fold(q)
				.split(/[^\p{L}\p{N}]+/u)
				.filter(Boolean);
			if (words.length === 0) return { reminders: [], more: false };
			const hits = rows.filter((r) => {
				const text = fold(`${r.title} ${r.note ?? ''}`).split(/[^\p{L}\p{N}]+/u);
				return words.every((w) => text.some((t) => t.startsWith(w)));
			});
			return { reminders: hits.slice(0, limit).map((r) => out(r, false)), more: false };
		},
		async summary(until) {
			const t = now().getTime();
			const end = until ? Date.parse(until) : t;
			const open = rows.filter((r) => !r.done);
			const due = (r: Row) => (r.dueAt === null ? null : Date.parse(r.dueAt));
			return {
				overdue: open.filter((r) => (due(r) ?? Infinity) <= t).length,
				today: open.filter((r) => (due(r) ?? Infinity) < end).length,
				todo: open.length,
				scheduled: open.filter((r) => r.dueAt !== null).length,
				done: rows.length - open.length
			};
		}
	};
}
