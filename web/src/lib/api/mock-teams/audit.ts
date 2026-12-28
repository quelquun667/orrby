import { API_BASE, ApiError } from '../client.ts';
import { auditQuery, type AuditApi, type AuditFilter } from '../teams/audit.ts';
import type { AuditAction, AuditArea, AuditEvent, AuditSettings, FieldErrors } from '../types.ts';
import type { MockTeamsContext } from './context.ts';

/*
 * The mock of api.teams.audit (#277), for `npm run dev:mock` and the tests:
 * the same rules as the contract (types.ts, "Teams: the audit log"), kept in memory.
 * This file belongs to #277 alone.
 */

/** Lines in a page of GET /admin/audit. */
export const AUDIT_PAGE_SIZE = 100;
/** The bounds of `audit_retention_days`. */
export const MIN_RETENTION_DAYS = 30;
export const MAX_RETENTION_DAYS = 3650;

const HOUR = 3_600_000;
const AREAS: readonly AuditArea[] = [
	'auth',
	'user',
	'group',
	'space',
	'node',
	'link',
	'token',
	'setting',
	'storage',
	'mount',
	'addon',
	'upload'
];

const invalid = (fields?: FieldErrors) =>
	new ApiError(422, 'validation', 'Some fields are invalid.', { fields });

/** The first millisecond of an ISO date (yyyy-mm-dd, UTC), or null when it is not one. */
function dayStart(value: string | undefined): number | null | undefined {
	if (value === undefined || value === '') return undefined;
	if (!/^\d{4}-\d{2}-\d{2}$/u.test(value)) return null;
	const time = Date.parse(`${value}T00:00:00Z`);
	return Number.isNaN(time) ? null : time;
}

/** A field of the CSV: a leading = + - @ tab or CR gets a quote, as the server's csvSafe. */
function csvField(value: string | number | null | undefined): string {
	let v = value === null || value === undefined ? '' : String(value);
	if (/^[=+\-@\t\r]/u.test(v)) v = `'${v}`;
	return /[",\r\n]/u.test(v) ? `"${v.replaceAll('"', '""')}"` : v;
}

/** The CSV of GET /admin/audit.csv for these lines (newest first). */
export function auditCsv(rows: readonly AuditEvent[]): string {
	const header =
		'id,at,actor_id,actor,action,target_kind,target_id,target,space_id,space,ip,details';
	const lines = rows.map((e) =>
		[
			e.id,
			e.at,
			e.actor?.id,
			e.actor?.name,
			e.action,
			e.target?.kind,
			e.target?.id,
			e.target?.label,
			e.space?.id,
			e.space?.name,
			e.ip,
			JSON.stringify(e.details)
		]
			.map(csvField)
			.join(',')
	);
	return [header, ...lines].join('\r\n') + '\r\n';
}

export function mockAudit(context: MockTeamsContext): AuditApi {
	let retentionDays = 180;
	// A lowering waits 7 days (the server's rule): the retention kept meanwhile.
	let inForceDays = retentionDays;
	let pendingFrom: string | null = null;
	let events: AuditEvent[] | null = null;

	/** Built on the first read, when the accounts of the demo exist. */
	function seed(): AuditEvent[] {
		const users = context.users();
		const person = (id: number, fallback: string) => ({
			id,
			name: users.find((u) => u.id === id)?.username ?? fallback
		});
		const alex = person(1, 'alex');
		const camille = person(2, 'camille');
		const sam = person(3, 'sam');
		const RH = { id: 501, name: 'RH' };
		const compta = { id: 502, name: 'Compta' };
		const archives = { id: 503, name: 'Archives 2024' };
		const out: Omit<AuditEvent, 'id'>[] = [];
		const add = (
			hoursAgo: number,
			actor: AuditEvent['actor'],
			action: AuditAction,
			target: AuditEvent['target'],
			space: AuditEvent['space'],
			ip: string,
			details: AuditEvent['details'] = {}
		) =>
			out.push({
				at: new Date(context.now() - hoursAgo * HOUR).toISOString(),
				actor,
				action,
				target,
				space,
				ip,
				details
			});
		const user = (p: { id: number; name: string }) => ({
			kind: 'user' as const,
			id: String(p.id),
			label: p.name
		});
		const A = '192.168.1.20';
		const C = '192.168.1.34';
		const S = '10.8.0.7';

		// The newest first, written oldest first below.
		add(2400, alex, 'setting.setup', null, null, A);
		add(2399, alex, 'user.create', user(camille), null, A, { level: 'user' });
		add(2399, alex, 'user.create', user(sam), null, A, { level: 'user' });
		add(1500, alex, 'group.create', { kind: 'group', id: '1', label: 'RH' }, null, A, {
			name: 'RH'
		});
		add(1499, alex, 'group.member_add', { kind: 'group', id: '1', label: 'RH' }, null, A, {
			member: camille.name
		});
		add(1200, alex, 'space.create', { kind: 'space', id: '501', label: 'RH' }, RH, A, {
			name: 'RH'
		});
		add(1199, alex, 'space.access', { kind: 'space', id: '501', label: 'RH' }, RH, A, {
			group: 'RH',
			new_level: 'write'
		});
		add(1100, alex, 'space.create', { kind: 'space', id: '502', label: 'Compta' }, compta, A, {
			name: 'Compta'
		});
		add(900, alex, 'node.access', { kind: 'node', id: '88', label: 'Paie' }, compta, A, {
			group: 'RH',
			new_level: 'read'
		});
		add(899, alex, 'node.access', { kind: 'node', id: '88', label: 'Paie' }, compta, A, {
			group: 'RH',
			old_level: 'read',
			new_level: 'write'
		});
		add(898, alex, 'node.access', { kind: 'node', id: '90', label: 'Contrats' }, compta, A, {
			kind: 'inherit',
			enabled: false
		});
		add(800, alex, 'space.quota', { kind: 'space', id: '501', label: 'RH' }, RH, A, {
			old_bytes: null,
			new_bytes: 50 * 1024 ** 3,
			percent: 90,
			mode: 'block'
		});
		add(
			700,
			alex,
			'setting.file_type_add',
			{ kind: 'setting', id: 'file_types', label: 'exe' },
			null,
			A,
			{
				pattern: 'exe',
				effect: 'deny',
				scope: 'server'
			}
		);
		add(600, camille, 'auth.login', user(camille), null, C);
		add(
			590,
			camille,
			'link.create',
			{ kind: 'link', id: '12', label: 'Bilan 2025.pdf' },
			RH,
			C
		);
		add(
			580,
			camille,
			'token.create',
			{ kind: 'token', id: '3', label: 'Sauvegarde' },
			null,
			C,
			{
				scope: 'read'
			}
		);
		add(500, null, 'auth.login_failed', null, null, '203.0.113.9', { reason: 'unknown_name' });
		add(499, null, 'auth.login_failed', user(sam), null, '203.0.113.9', {
			reason: 'wrong_password'
		});
		add(498, sam, 'auth.login', user(sam), null, S);
		add(497, sam, 'auth.login', user(sam), null, S, { kind: 'two_factor' });
		add(400, sam, 'upload.refused', null, RH, S, {
			reason: 'file_type',
			name: 'installer.exe',
			bytes: 48_000_000
		});
		add(399, sam, 'upload.refused', null, compta, S, {
			reason: 'quota',
			name: 'Archive complète.zip',
			bytes: 3 * 1024 ** 3
		});
		// A visitor of a drop link: no actor, the link as target, the visitor's address.
		add(
			398,
			null,
			'upload.refused',
			{ kind: 'link', id: '7', label: 'Dépôt factures' },
			compta,
			'198.51.100.23',
			{ reason: 'file_type', name: 'script.bat', bytes: 12_000 }
		);
		add(300, alex, 'user.update', user(sam), null, A, {
			setting: 'link_permission',
			old: 'default',
			new: 'allowed'
		});
		add(299, alex, 'user.quota', user(sam), null, A, {
			old_bytes: null,
			new_bytes: 20 * 1024 ** 3,
			percent: 85,
			mode: 'warn'
		});
		add(250, alex, 'mount.add', { kind: 'mount', id: '7', label: 'Scans' }, null, A, {
			name: 'Scans',
			read_only: true
		});
		add(240, alex, 'addon.update', { kind: 'addon', id: 'notes', label: 'Notes' }, null, A, {
			setting: 'max_note_kib'
		});
		add(200, alex, 'storage.update', { kind: 'storage', id: 's3', label: 'S3' }, null, A, {
			kind: 's3_keys'
		});
		add(150, alex, 'group.member_remove', { kind: 'group', id: '1', label: 'RH' }, null, A, {
			member: sam.name
		});
		add(120, alex, 'token.revoke', { kind: 'token', id: '3', label: 'Sauvegarde' }, null, A, {
			member: camille.name
		});
		add(
			100,
			alex,
			'setting.update',
			{ kind: 'setting', id: 'audit', label: 'audit_retention_days' },
			null,
			A,
			{
				setting: 'audit_retention_days',
				old: '90',
				new: '180'
			}
		);
		add(
			80,
			alex,
			'space.delete',
			{ kind: 'space', id: '503', label: 'Archives 2024' },
			archives,
			A
		);
		add(30, alex, 'user.password_reset', user(sam), null, A);
		add(
			3,
			alex,
			'setting.update',
			{ kind: 'setting', id: 'server_time_zone', label: 'server_time_zone' },
			null,
			A,
			{ setting: 'server_time_zone', old: 'UTC', new: 'Europe/Paris' }
		);
		add(5, alex, 'auth.login', user(alex), null, A);

		// A long tail of sign-ins, so that there is more than one page to read.
		for (let i = 0; i < 100; i++) {
			const who = i % 3 === 0 ? sam : i % 3 === 1 ? camille : alex;
			add(
				3000 + i * 7,
				who,
				'auth.login',
				user(who),
				null,
				who === sam ? S : who === alex ? A : C
			);
		}

		return out
			.sort((a, b) => Date.parse(a.at) - Date.parse(b.at))
			.map((e, i) => ({ ...e, id: i + 1 }));
	}

	function selection(filter: AuditFilter): AuditEvent[] {
		const from = dayStart(filter.from);
		const to = dayStart(filter.to);
		if (from === null || to === null) throw invalid();
		if (filter.area && !AREAS.includes(filter.area)) throw invalid();
		events ??= seed();
		return events
			.filter((e) => {
				if (filter.actor && e.actor?.id !== filter.actor) return false;
				if (filter.area && e.action.split('.')[0] !== filter.area) return false;
				if (filter.space && e.space?.id !== filter.space) return false;
				const at = Date.parse(e.at);
				if (from !== undefined && at < from) return false;
				if (to !== undefined && at >= to) return false;
				return true;
			})
			.sort((a, b) => b.id - a.id);
	}

	return {
		async list(filter) {
			await context.delay();
			context.admin();
			let all = selection(filter);
			if (filter.before) {
				const before = filter.before;
				all = all.filter((e) => e.id < before);
			}
			const page = all.slice(0, AUDIT_PAGE_SIZE);
			return {
				events: page.map((e) => ({ ...e, details: { ...e.details } })),
				nextBefore: all.length > page.length ? (page[page.length - 1]?.id ?? null) : null
			};
		},
		// No server under dev:mock: the link carries the file itself, built
		// as GET /admin/audit.csv builds it (same columns, same neutralized
		// formulas). A filter the server would refuse falls back to its address.
		csvUrl(filter) {
			let rows: AuditEvent[];
			try {
				rows = selection(filter);
			} catch {
				return `${API_BASE}/admin/audit.csv${auditQuery(filter, false)}`;
			}
			return `data:text/csv;charset=utf-8,${encodeURIComponent(auditCsv(rows))}`;
		},
		async getSettings() {
			await context.delay();
			context.admin();
			if (pendingFrom && Date.parse(pendingFrom) <= Date.now()) {
				inForceDays = retentionDays;
				pendingFrom = null;
			}
			return { retentionDays, inForceDays, pendingFrom };
		},
		async saveSettings(settings: AuditSettings) {
			await context.delay();
			context.admin();
			const days = settings?.retentionDays;
			if (!Number.isInteger(days) || days < MIN_RETENTION_DAYS || days > MAX_RETENTION_DAYS) {
				throw invalid({ retentionDays: 'invalid' });
			}
			if (days !== retentionDays) {
				if (days >= inForceDays) {
					inForceDays = days;
					pendingFrom = null;
				} else {
					pendingFrom = new Date(Date.now() + 7 * 24 * 60 * 60 * 1000).toISOString();
				}
			}
			retentionDays = days;
			return { retentionDays, inForceDays, pendingFrom };
		}
	};
}
