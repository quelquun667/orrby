import type { CheckFinding, CheckId, CheckStatus, MountCheck } from '#lib/api/types.ts';
import { formatBytes, formatExactDate } from '#lib/i18n/format.ts';
import { getLocale } from '#lib/i18n/locale.ts';
import * as m from '#lib/paraglide/messages.js';
import { folderName, formatCount, skippedText } from './mounts.ts';

/*
 * The checkup, as pure functions. The server sends ids, statuses, reasons
 * and numbers, never sentences: the text comes from the messages
 * `checkup_<id>_<reason>` (dots as underscores) with what to do in
 * `checkup_<id>_<reason>_todo`. The S3 steps share the texts of their
 * reasons (`checkup_s3_<reason>`), because "access denied" reads the same on
 * every step; the step's title goes in as `{step}`.
 */

type Message = (params?: Record<string, string | number>) => string;
const messages = m as unknown as Record<string, Message | undefined>;

/** From the most serious to the least: what to fix first comes first. */
const SEVERITY: Record<CheckStatus, number> = { problem: 0, warning: 1, unchecked: 2, ok: 3 };

/** A stable sort by gravity: findings of equal gravity keep the server's order. */
export function sortBySeverity(findings: readonly CheckFinding[]): CheckFinding[] {
	return findings
		.map((finding, index) => ({ finding, index }))
		.sort(
			(a, b) => SEVERITY[a.finding.status] - SEVERITY[b.finding.status] || a.index - b.index
		)
		.map(({ finding }) => finding);
}

export type CheckCounts = Record<CheckStatus, number>;

export function countByStatus(findings: readonly CheckFinding[]): CheckCounts {
	const counts: CheckCounts = { ok: 0, warning: 0, problem: 0, unchecked: 0 };
	for (const finding of findings) counts[finding.status]++;
	return counts;
}

/** True when a line is a `problem`: what the server calls "not ok" for a test. */
export const hasProblem = (findings: readonly CheckFinding[]): boolean =>
	findings.some((finding) => finding.status === 'problem');

/** The steps that test the S3 service itself, from reaching it to deleting the test object. */
const S3_SERVICE_STEPS: ReadonlySet<string> = new Set([
	's3.reach',
	's3.clock',
	's3.credentials',
	's3.bucket',
	's3.write',
	's3.read',
	's3.delete'
]);

/** True when a step of the S3 test (reach to delete) is a `problem`: the service does not answer well. */
export const s3ServiceFails = (findings: readonly CheckFinding[]): boolean =>
	findings.some((f) => f.status === 'problem' && S3_SERVICE_STEPS.has(f.id));

/**
 * True when any `s3.*` line is a `problem` (the service, or its keys): what
 * stops the setup from creating the instance. Other problems only warn.
 */
export const s3Problem = (findings: readonly CheckFinding[]): boolean =>
	findings.some((f) => f.status === 'problem' && f.id.startsWith('s3.'));

/**
 * The (id, reason) pairs the server can send (internal/checkup, contract
 * PR #90). A test checks that each one has its text in both languages.
 * `ok` is the plain ok of every id.
 */
export const KNOWN_REASONS: Record<CheckId, readonly string[]> = {
	'disk.free': ['ok', 'low', 'very_low', 'measure_failed'],
	'disk.size': ['ok', 'small', 'measure_failed'],
	'data.writable': ['ok', 'not_writable', 'measure_failed'],
	'data.owner': ['ok', 'other_owner', 'open_to_others', 'measure_failed'],
	's3.reach': ['ok', 'dns', 'refused', 'timeout', 'tls', 'not_s3', 'other'],
	's3.clock': ['ok', 'skewed', 'no_date'],
	's3.credentials': ['ok', 'access_key', 'signature', 'time_skewed', 'denied', 'other'],
	's3.bucket': ['ok', 'no_bucket', 'wrong_region', 'denied', 'list_denied', 'other'],
	's3.write': ['ok', 'denied', 'other'],
	's3.read': ['ok', 'denied', 'mismatch', 'other'],
	's3.delete': ['ok', 'denied', 'other'],
	's3.keys': ['ok', 'vault_locked', 'keys_missing', 'misconfigured'],
	's3.encryption': [
		'ok',
		'running',
		'off',
		'pending',
		'key_not_downloaded',
		'paused',
		'problems'
	],
	's3.versions': ['ok', 'none', 'kept'],
	'secrets.key': ['saved', 'locked'],
	'https.certificate': [
		'ok',
		'clock_behind',
		'no_base_url',
		'plain_http',
		'unreachable',
		'expires_soon',
		'expired',
		'untrusted',
		'wrong_name'
	],
	'proxy.trusted': ['direct', 'declared', 'undeclared']
};

/**
 * The reasons of each check of a mounted space (internal/checkup/mounts.go,
 * contract PR #92), by check. The id is `mount.<space id>.<check>` and the
 * texts are `checkup_mount_<check>_<reason>`; `skipped` on an `unchecked`
 * line (an earlier check failed) is the generic one, `skipped` on a warning
 * of `indexed` is the items the scan left out.
 */
export const KNOWN_MOUNT_REASONS: Record<MountCheck, readonly string[]> = {
	present: [
		'ok',
		'missing',
		'not_dir',
		'offline',
		'suspect_empty',
		'replaced',
		'is_data',
		'contains_data',
		'inside_data',
		'not_under_mounts',
		'unverified',
		'bad_path'
	],
	readable: ['ok', 'denied'],
	writable: ['ok', 'not_writable', 'not_tried', 'read_only_space'],
	trash: ['taken'],
	indexed: ['ok', 'skipped', 'scanning', 'error'],
	watch: ['ok', 'off', 'partial', 'unsupported'],
	data_dir: ['ok', 'inside']
};

/** The reasons that are an `unchecked` line, not a problem: the text has nothing to do. */
export const MOUNT_UNCHECKED_REASONS: ReadonlySet<string> = new Set([
	'read_only_space',
	'scanning',
	'not_tried',
	'off'
]);

/** The reasons that are a warning. */
export const MOUNT_WARNING_REASONS: ReadonlySet<string> = new Set([
	'skipped',
	'partial',
	'unsupported'
]);

/** The backends `disk.free` tells apart (its param `backend`): S3 has texts of its own. */
export const DISK_FREE_BACKENDS = ['local', 's3'] as const;

/** `mount.3.watch` is the check `mount_watch`: the space's number is a param, not part of the text. */
const slug = (id: string) => id.replace(/^mount\.\d+\./, 'mount.').replaceAll('.', '_');

/** The message keys to try for a finding, most specific first. */
export function textKeys(finding: CheckFinding): string[] {
	const { id, status, reason } = finding;
	if (reason === 'skipped' && status === 'unchecked') return ['checkup_skipped'];
	if (reason === 'not_implemented') return ['checkup_not_implemented'];
	const keys: string[] = [];
	// With S3 the data disk keeps less, but every upload whole: its own text.
	const variant = id === 'disk.free' && finding.params?.backend === 's3' ? '_s3' : '';
	if (reason && variant) keys.push(`checkup_${slug(id)}_${reason}${variant}`);
	if (reason) keys.push(`checkup_${slug(id)}_${reason}`);
	if (status === 'ok' && variant) keys.push(`checkup_${slug(id)}_ok${variant}`);
	if (status === 'ok') keys.push(`checkup_${slug(id)}_ok`);
	if (reason && id.startsWith('s3.')) keys.push(`checkup_s3_${reason}`);
	keys.push('checkup_unknown');
	return keys;
}

/** The title of a line: what is checked. */
export function checkTitle(id: CheckId, name?: string | number): string {
	const title = (messages[`checkup_${slug(id)}_title`] ?? (() => id))();
	// The lines of a mounted space say which space, since several share a title.
	return id.startsWith('mount.') && name !== undefined ? `${title} · ${name}` : title;
}

const PARAM_NAMES = [
	'free',
	'total',
	'percent',
	'path',
	'days',
	'host',
	'issuer',
	'peer',
	'count',
	'minutes',
	'direction',
	'owner',
	'process',
	'mode',
	'proxies',
	'notBefore',
	'requests',
	'lastSeen',
	'name',
	'error',
	'files',
	'dirs',
	'watches',
	'limit',
	'fsType',
	'low',
	'veryLow'
];

/** The numbers of a finding, written for the person: sizes in Go, minutes, days. */
export function checkupParams(finding: CheckFinding): Record<string, string | number> {
	const raw = finding.params ?? {};
	const out: Record<string, string | number> = {
		step: checkTitle(finding.id),
		reason: finding.reason ?? ''
	};
	const locale = getLocale();
	// A number the server did not send reads as a dash, never as "undefined".
	for (const name of PARAM_NAMES) out[name] = '–';
	// Strings and numbers go in the text as they are; a flag (fsReadOnly) and
	// an object (skipped) are not text.
	for (const [key, value] of Object.entries(raw)) {
		if (typeof value === 'string' || typeof value === 'number') out[key] = value;
	}
	// `files`, `dirs`, `limit` and `days` stay numbers: their texts have a singular and a plural,
	// and write the number themselves in the person's language.
	if (typeof raw.watches === 'number') out.watches = formatCount(raw.watches);
	if (typeof raw.daysLeft === 'number') out.days = raw.daysLeft;
	if (typeof raw.bytes === 'number') out.bytes = formatBytes(raw.bytes, locale);
	// The scan's skipped items arrive as an object (reason -> count); the text gets a sentence.
	if (typeof raw.skipped === 'object') out.skipped = skippedText(raw.skipped);
	if (typeof raw.freeBytes === 'number') out.free = formatBytes(raw.freeBytes, locale);
	if (typeof raw.totalBytes === 'number') out.total = formatBytes(raw.totalBytes, locale);
	if (typeof raw.lowBytes === 'number') out.low = formatBytes(raw.lowBytes, locale);
	if (typeof raw.veryLowBytes === 'number') out.veryLow = formatBytes(raw.veryLowBytes, locale);
	if (typeof raw.freePercent === 'number') out.percent = Math.round(raw.freePercent);
	if (typeof raw.skewSeconds === 'number') {
		out.minutes = Math.max(1, Math.round(Math.abs(raw.skewSeconds) / 60));
		out.direction = raw.skewSeconds > 0 ? m.checkup_dir_ahead() : m.checkup_dir_behind();
	}
	if (typeof raw.notBefore === 'string' && !Number.isNaN(Date.parse(raw.notBefore))) {
		out.notBefore = formatExactDate(new Date(raw.notBefore), locale);
	}
	if (typeof raw.lastSeen === 'string' && !Number.isNaN(Date.parse(raw.lastSeen))) {
		out.lastSeen = formatExactDate(new Date(raw.lastSeen), locale);
	}
	if (raw.uid !== undefined) out.owner = `${raw.uid}:${raw.gid ?? '?'}`;
	if (raw.processUid !== undefined) out.process = `${raw.processUid}:${raw.processGid ?? '?'}`;
	return out;
}

export interface CheckupText {
	title: string;
	text: string;
	/** What to do; null when there is nothing to do. */
	todo: string | null;
	/** A reminder under an ok line (not a warning): back up secret.key. */
	reminder: string | null;
}

/** The sentences of one finding. */
export function checkupText(finding: CheckFinding): CheckupText {
	const params = checkupParams(finding);
	const key = textKeys(finding).find((candidate) => messages[candidate]) ?? 'checkup_unknown';
	const text = messages[key]?.(params) ?? key;
	// A plain ok has nothing to do; everything else says what to do when the text has one.
	const todo = finding.status === 'ok' ? null : (messages[`${key}_todo`]?.(params) ?? null);
	const reminder = finding.params?.remind === 'backup' ? m.checkup_remind_backup() : null;
	const name = finding.params?.name;
	return {
		title: checkTitle(finding.id, typeof name === 'string' ? name : undefined),
		text,
		todo,
		reminder
	};
}

/** The status in words: never the colour alone. */
export function statusLabel(status: CheckStatus): string {
	return {
		ok: m.checkup_status_ok,
		warning: m.checkup_status_warning,
		problem: m.checkup_status_problem,
		unchecked: m.checkup_status_unchecked
	}[status]();
}

/** One sentence for the whole report, for the heading and the screen reader. */
export function summaryText(findings: readonly CheckFinding[]): string {
	const counts = countByStatus(findings);
	if (counts.problem > 0) return m.checkup_summary_problems({ count: counts.problem });
	if (counts.warning > 0) return m.checkup_summary_warnings({ count: counts.warning });
	if (counts.unchecked > 0) return m.checkup_summary_unchecked({ count: counts.unchecked });
	return m.checkup_summary_ok();
}

/** `mount.3.watch` is a line of the space 3. */
const mountSpace = (finding: CheckFinding): string | null =>
	/^mount\.(\d+)\./.exec(finding.id)?.[1] ?? null;

export const isMountFinding = (finding: CheckFinding): boolean => mountSpace(finding) !== null;

/**
 * The lines of each folder the wizard sends, in the order of the request:
 * the server lists the lines of one folder together, in the order it was
 * given them. When the numbers do not add up, the folder's name finds them.
 */
export function mountFindingGroups(
	findings: readonly CheckFinding[],
	folders: readonly string[]
): CheckFinding[][] {
	const groups = new Map<string, CheckFinding[]>();
	for (const finding of findings) {
		const space = mountSpace(finding);
		if (space !== null) groups.set(space, [...(groups.get(space) ?? []), finding]);
	}
	const ordered = [...groups.values()];
	if (ordered.length === folders.length) return ordered;
	return folders.map(
		(path) => ordered.find((group) => group[0]?.params?.name === folderName(path)) ?? []
	);
}

/** The lines of a folder that are worth the person's eyes: not the ones that went well. */
export const mountAttention = (findings: readonly CheckFinding[]): CheckFinding[] =>
	sortBySeverity(findings).filter(
		(finding) =>
			finding.status === 'problem' ||
			finding.status === 'warning' ||
			(finding.status === 'unchecked' && !MOUNT_UNCHECKED_REASONS.has(finding.reason ?? ''))
	);

/** The worst status of a set of lines; `ok` when there are none. */
export function worstStatus(findings: readonly CheckFinding[]): CheckStatus {
	const counts = countByStatus(findings);
	if (counts.problem > 0) return 'problem';
	if (counts.warning > 0) return 'warning';
	return counts.unchecked > 0 && counts.ok === 0 ? 'unchecked' : 'ok';
}
