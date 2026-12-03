import { sameName } from '#lib/admin/teams-pending.ts';
import { ApiError } from '../client.ts';
import type {
	AccessEntryRequest,
	AccessLevel,
	FieldCode,
	Group,
	GroupDetail,
	GroupSource,
	LinkPermissionSetting,
	QuotaSettings,
	TeamSpace
} from '../types.ts';
import type { GroupsApi } from '../teams/groups.ts';
import type { MockTeamsContext } from './context.ts';

/*
 * The mock of api.teams.groups (#272), for `npm run dev:mock` and the tests:
 * the same rules as the contract (types.ts, "Teams: groups" and "Teams: team spaces"), kept in memory,
 * in the server's order: the fields first (422), then the row (404), then
 * the conflicts, then `quota` (QuotaSettings, #274), as the server does.
 * The directory group shows the read-only path (409 `group_from_directory`).
 * This file belongs to #272 alone.
 */

const DAY = 24 * 3600 * 1000;
const NO_QUOTA: QuotaSettings = {
	bytes: null,
	unlimited: false,
	alertPercent: null,
	fullMode: null
};

interface MockGroup {
	id: number;
	name: string;
	source: GroupSource;
	memberIds: number[];
	linkPermission: Group['linkPermission'];
	quota: QuotaSettings;
	createdAt: string;
	directoryMissingSince?: string;
}

interface MockSpace {
	id: number;
	name: string;
	createdAt: string;
	usedBytes: number;
	quota: QuotaSettings;
	access: AccessEntryRequest[];
	deletedAt: number | null;
}

const invalid = (field: string, code: FieldCode = 'invalid') =>
	new ApiError(422, 'validation', 'Some fields are invalid.', { fields: { [field]: code } });

/** The name rule of a group (slash allowed) or a team space. */
function cleanName(raw: string | undefined, slash: boolean): string {
	const name = (raw ?? '').trim();
	if (!name) throw invalid('name', 'required');
	if ([...name].length > 64) throw invalid('name', 'too_long');
	// eslint-disable-next-line no-control-regex -- the rule is about control characters
	if (/[\u0000-\u001f\u007f-\u009f]/.test(name) || (!slash && name.includes('/')))
		throw invalid('name');
	return name;
}

const same = sameName;

const LEVELS: readonly AccessLevel[] = ['drop', 'read', 'write', 'full'];
const LINKS: readonly LinkPermissionSetting[] = ['default', 'allowed', 'forbidden'];

function checkLink(value: LinkPermissionSetting | undefined) {
	if (value !== undefined && !LINKS.includes(value)) throw invalid('linkPermission');
}

/**
 * The field rules of a sent QuotaSettings (quota.ParseSettings): the saved
 * settings, or undefined when `quota` is not sent (kept). A team space has
 * no `unlimited`.
 */
function checkQuota(
	value: QuotaSettings | undefined,
	forSpace: boolean
): QuotaSettings | undefined {
	if (value === undefined || value === null) return undefined;
	if (typeof value !== 'object') throw invalid('quota');
	const whole = (v: unknown, lo: number, hi: number) =>
		typeof v === 'number' && Number.isInteger(v) && v >= lo && v <= hi;
	const bytes = value.bytes ?? null;
	const alertPercent = value.alertPercent ?? null;
	const fullMode = value.fullMode ?? null;
	const unlimited = value.unlimited === true;
	if (bytes !== null && !whole(bytes, 0, Number.MAX_SAFE_INTEGER)) throw invalid('quota.bytes');
	if (unlimited && (forSpace || bytes !== null)) throw invalid('quota.unlimited');
	if (alertPercent !== null && !whole(alertPercent, 1, 100)) throw invalid('quota.alertPercent');
	if (fullMode !== null && fullMode !== 'block' && fullMode !== 'warn')
		throw invalid('quota.fullMode');
	return { bytes, unlimited, alertPercent, fullMode };
}

const fromDirectory = () =>
	new ApiError(409, 'group_from_directory', 'This group comes from the directory.');

export function mockGroups(context: MockTeamsContext): GroupsApi {
	const at = (days: number) => new Date(context.now() - days * DAY).toISOString();
	const groups: MockGroup[] = [
		{
			id: 1,
			name: 'RH',
			source: 'local',
			memberIds: [2],
			linkPermission: 'default',
			quota: { ...NO_QUOTA },
			createdAt: at(40)
		},
		{
			id: 2,
			name: 'Comptables',
			source: 'local',
			memberIds: [1, 2],
			linkPermission: 'forbidden',
			quota: { ...NO_QUOTA },
			createdAt: at(30)
		},
		{
			id: 3,
			name: 'Direction',
			source: 'ldap',
			memberIds: [1],
			linkPermission: 'default',
			quota: { ...NO_QUOTA },
			createdAt: at(60)
		}
	];
	const spaces: MockSpace[] = [
		{
			id: 501,
			name: 'RH',
			createdAt: at(40),
			usedBytes: 3_400_000_000,
			quota: { ...NO_QUOTA, bytes: 50_000_000_000 },
			access: [{ principal: { kind: 'group', id: 1 }, level: 'write' }],
			deletedAt: null
		},
		{
			id: 502,
			name: 'Compta',
			createdAt: at(30),
			usedBytes: 12_800_000_000,
			quota: { ...NO_QUOTA },
			access: [
				{ principal: { kind: 'group', id: 2 }, level: 'full' },
				{ principal: { kind: 'user', id: 1 }, level: 'read' }
			],
			deletedAt: null
		},
		{
			id: 503,
			name: 'Archives 2024',
			createdAt: at(300),
			usedBytes: 800_000_000,
			quota: { ...NO_QUOTA },
			access: [],
			deletedAt: context.now() - 4 * DAY
		}
	];
	let nextId = 600;

	const nameOf = (entry: AccessEntryRequest) =>
		entry.principal.kind === 'user'
			? (context.users().find((u) => u.id === entry.principal.id)?.username ?? '')
			: (groups.find((g) => g.id === entry.principal.id)?.name ?? '');

	const groupOf = (g: MockGroup): Group => ({
		id: g.id,
		name: g.name,
		source: g.source,
		memberCount: g.memberIds.length,
		quota: { ...g.quota },
		linkPermission: g.linkPermission,
		createdAt: g.createdAt,
		...(g.directoryMissingSince ? { directoryMissingSince: g.directoryMissingSince } : {})
	});

	const detailOf = (g: MockGroup): GroupDetail => ({
		...groupOf(g),
		members: context
			.users()
			.filter((u) => g.memberIds.includes(u.id))
			.map((u) => ({
				id: u.id,
				username: u.username,
				disabled: u.disabled,
				source: u.source
			})),
		access: spaces
			.filter((s) => s.deletedAt === null)
			.flatMap((s) =>
				s.access
					.filter((e) => e.principal.kind === 'group' && e.principal.id === g.id)
					.map((e) => ({
						spaceId: s.id,
						spaceName: s.name,
						nodeId: null,
						path: '',
						level: e.level
					}))
			)
	});

	const spaceOf = (s: MockSpace): TeamSpace => {
		const limit = s.quota.bytes;
		const alertPercent = s.quota.alertPercent ?? 90;
		const fullMode = s.quota.fullMode ?? 'block';
		const used = s.usedBytes;
		const state =
			limit === null
				? 'ok'
				: fullMode === 'block' && used >= limit
					? 'full'
					: fullMode === 'warn' && used > limit
						? 'over'
						: used >= limit || used * 100 >= limit * alertPercent
							? 'alert'
							: 'ok';
		return {
			id: s.id,
			name: s.name,
			createdAt: s.createdAt,
			usedBytes: s.usedBytes,
			quota: { ...s.quota },
			effectiveQuota: {
				limitBytes: limit,
				source: limit === null ? 'none' : 'own',
				alertPercent,
				fullMode,
				usedBytes: s.usedBytes,
				state
			},
			access: s.access.map((e) => ({
				principal: { ...e.principal, name: nameOf(e) },
				level: e.level
			})),
			deletedAt: s.deletedAt === null ? null : new Date(s.deletedAt).toISOString(),
			purgeAt: s.deletedAt === null ? null : new Date(s.deletedAt + 30 * DAY).toISOString()
		};
	};

	const findGroup = (id: number) => {
		const g = groups.find((x) => x.id === id);
		if (!g) throw new ApiError(404, 'not_found', 'No such group.');
		return g;
	};
	const findSpace = (id: number, live = true) => {
		const s = spaces.find((x) => x.id === id);
		if (!s || (live && s.deletedAt !== null))
			throw new ApiError(404, 'not_found', 'No such team space.');
		return s;
	};
	const checkMembers = (ids: number[] | undefined) => {
		if (ids && ids.some((id) => !context.users().some((u) => u.id === id)))
			throw invalid('memberIds');
	};
	const checkAccess = (entries: AccessEntryRequest[] | undefined) => {
		const seen = new Set<string>();
		for (const e of entries ?? []) {
			const key = `${e.principal.kind}:${e.principal.id}`;
			if (seen.has(key) || !nameOf(e) || !LEVELS.includes(e.level)) throw invalid('access');
			seen.add(key);
		}
	};
	const groupTaken = (name: string, except: number) =>
		groups.some((g) => g.id !== except && same(g.name, name));
	const spaceTaken = (name: string, except: number) =>
		spaces.some((s) => s.id !== except && s.deletedAt === null && same(s.name, name));
	const copyAccess = (entries: AccessEntryRequest[]) =>
		entries.map((e) => ({ principal: { ...e.principal }, level: e.level }));

	return {
		async listGroups() {
			await context.delay();
			context.admin();
			return {
				groups: [...groups].sort((a, b) => a.name.localeCompare(b.name)).map(groupOf)
			};
		},
		async getGroup(id) {
			await context.delay();
			context.admin();
			return detailOf(findGroup(id));
		},
		async createGroup(request) {
			await context.delay();
			context.admin();
			const name = cleanName(request.name, true);
			checkLink(request.linkPermission);
			if (groupTaken(name, 0)) throw invalid('name', 'taken');
			checkMembers(request.memberIds);
			const quota = checkQuota(request.quota, false) ?? { ...NO_QUOTA };
			const g: MockGroup = {
				id: nextId++,
				name,
				source: 'local',
				memberIds: [...new Set(request.memberIds ?? [])],
				linkPermission: request.linkPermission ?? 'default',
				quota,
				createdAt: new Date(context.now()).toISOString()
			};
			groups.push(g);
			return detailOf(g);
		},
		async updateGroup(id, request) {
			await context.delay();
			context.admin();
			const typed = request.name === undefined ? undefined : cleanName(request.name, true);
			checkLink(request.linkPermission);
			const g = findGroup(id);
			if (g.source !== 'local' && (typed !== undefined || request.memberIds !== undefined))
				throw fromDirectory();
			const name = typed ?? g.name;
			if (typed !== undefined && groupTaken(name, id)) throw invalid('name', 'taken');
			checkMembers(request.memberIds);
			const quota = checkQuota(request.quota, false);
			g.name = name;
			if (quota) g.quota = quota;
			if (request.memberIds) g.memberIds = [...new Set(request.memberIds)];
			if (request.linkPermission) g.linkPermission = request.linkPermission;
			return detailOf(g);
		},
		async deleteGroup(id) {
			await context.delay();
			context.admin();
			if (findGroup(id).source !== 'local') throw fromDirectory();
			groups.splice(
				groups.findIndex((g) => g.id === id),
				1
			);
			for (const s of spaces)
				s.access = s.access.filter(
					(e) => !(e.principal.kind === 'group' && e.principal.id === id)
				);
		},
		async listTeamSpaces() {
			await context.delay();
			context.admin();
			return {
				spaces: [...spaces].sort((a, b) => a.name.localeCompare(b.name)).map(spaceOf)
			};
		},
		async createTeamSpace(request) {
			await context.delay();
			context.admin();
			const name = cleanName(request.name, false);
			if (spaceTaken(name, 0)) throw invalid('name', 'taken');
			checkAccess(request.access);
			const quota = checkQuota(request.quota, true) ?? { ...NO_QUOTA };
			const s: MockSpace = {
				id: nextId++,
				name,
				createdAt: new Date(context.now()).toISOString(),
				usedBytes: 0,
				quota,
				access: copyAccess(request.access),
				deletedAt: null
			};
			spaces.push(s);
			return spaceOf(s);
		},
		async updateTeamSpace(id, request) {
			await context.delay();
			context.admin();
			const typed = request.name === undefined ? undefined : cleanName(request.name, false);
			const s = findSpace(id);
			const name = typed ?? s.name;
			if (typed !== undefined && spaceTaken(name, id)) throw invalid('name', 'taken');
			checkAccess(request.access);
			const quota = checkQuota(request.quota, true);
			s.name = name;
			if (quota) s.quota = quota;
			if (request.access) s.access = copyAccess(request.access);
			return spaceOf(s);
		},
		async deleteTeamSpace(id, request) {
			await context.delay();
			context.admin();
			const s = findSpace(id);
			const typed = request.confirmName.trim();
			if (!typed || !same(typed, s.name))
				throw new ApiError(
					409,
					'space_confirm_mismatch',
					'Type the name of the space to delete it.'
				);
			s.deletedAt = context.now();
		},
		async restoreTeamSpace(id) {
			await context.delay();
			context.admin();
			const s = findSpace(id, false);
			if (s.deletedAt === null || context.now() >= s.deletedAt + 30 * DAY)
				throw new ApiError(404, 'not_found', 'No such team space.');
			if (spaceTaken(s.name, id))
				throw new ApiError(
					409,
					'space_name_taken',
					'A space of the same name was created since.'
				);
			s.deletedAt = null;
			return spaceOf(s);
		}
	};
}
