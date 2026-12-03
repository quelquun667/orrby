import type {
	AccessEntryRequest,
	CreateGroupRequest,
	CreateTeamSpaceRequest,
	AccessLevel,
	GroupDetail,
	LinkPermissionSetting,
	QuotaSettings,
	TeamSpace,
	UpdateGroupRequest,
	UpdateTeamSpaceRequest
} from '#lib/api/types.ts';
import { quotaChange, quotaDraftOf, quotaSettingsOf, type QuotaDraft } from '#lib/admin/quotas.ts';
import type { Locale } from '#lib/i18n/locale.ts';

/*
 * The pending changes of Administration > Groups and > Team spaces (#272),
 * as pure decisions: each page keeps drafts next to what is saved, and
 * "Save" sends one request per changed row (owner's decision, 2026-11-15:
 * nothing about rights is applied before "Save").
 */

/**
 * The server's comparison of two names (`strings.EqualFold` after trimming):
 * the confirmation of a deletion and `taken`, whatever the case.
 */
export function sameName(a: string, b: string): boolean {
	return a.trim().toLowerCase() === b.trim().toLowerCase();
}

export interface GroupDraft {
	/** Stable key of the row: `g<id>` once saved, `new<n>` before. */
	key: string;
	id: number | null;
	name: string;
	memberIds: number[];
	linkPermission: LinkPermissionSetting;
	/** v0.6 (#274): the group's quota, the default of each member. */
	quota: QuotaSettings;
	quotaDraft: QuotaDraft;
	/** Marked for deletion. */
	remove: boolean;
	/** A directory group keeps its name and members. */
	readOnly: boolean;
}

/** No quota: a new group or space starts without one. */
export const NO_QUOTA: QuotaSettings = {
	bytes: null,
	unlimited: false,
	alertPercent: null,
	fullMode: null
};

export function groupDraftOf(g: GroupDetail, locale?: Locale): GroupDraft {
	return {
		key: `g${g.id}`,
		id: g.id,
		name: g.name,
		memberIds: g.members.map((member) => member.id).sort((a, b) => a - b),
		linkPermission: g.linkPermission,
		quota: { ...g.quota },
		quotaDraft: quotaDraftOf(g.quota, locale),
		remove: false,
		readOnly: g.source !== 'local'
	};
}

const sameIds = (a: readonly number[], b: readonly number[]) =>
	a.length === b.length &&
	[...a].sort((x, y) => x - y).every((id, i) => id === [...b].sort((x, y) => x - y)[i]);

export type GroupStep =
	| { kind: 'create'; key: string; request: CreateGroupRequest }
	| { kind: 'update'; key: string; id: number; request: UpdateGroupRequest }
	| { kind: 'delete'; key: string; id: number };

/** What saving a draft sends, or null when nothing changed (saved: the row as saved, if any). */
export function groupStep(saved: GroupDraft | undefined, draft: GroupDraft): GroupStep | null {
	if (draft.id === null || !saved) {
		if (draft.remove) return null;
		return {
			kind: 'create',
			key: draft.key,
			request: {
				name: draft.name.trim(),
				memberIds: [...draft.memberIds],
				linkPermission: draft.linkPermission,
				...quotaChange(NO_QUOTA, draft.quotaDraft)
			}
		};
	}
	if (draft.remove) return { kind: 'delete', key: draft.key, id: draft.id };
	const request: UpdateGroupRequest = { ...quotaChange(saved.quota, draft.quotaDraft) };
	if (!draft.readOnly && draft.name.trim() !== saved.name) request.name = draft.name.trim();
	if (!draft.readOnly && !sameIds(draft.memberIds, saved.memberIds))
		request.memberIds = [...draft.memberIds];
	if (draft.linkPermission !== saved.linkPermission)
		request.linkPermission = draft.linkPermission;
	return Object.keys(request).length
		? { kind: 'update', key: draft.key, id: draft.id, request }
		: null;
}

export interface SpaceDraft {
	key: string;
	id: number | null;
	name: string;
	access: AccessEntryRequest[];
	/** v0.6 (#274): the space's quota (never `unlimited`). */
	quota: QuotaSettings;
	quotaDraft: QuotaDraft;
	/** In use and marked for deletion, with the name typed again. */
	remove: boolean;
	confirmName: string;
	/** Deleted (restorable): shown apart, restored on "Save" when `restore`. */
	deleted: boolean;
	restore: boolean;
}

export function spaceDraftOf(s: TeamSpace, locale?: Locale): SpaceDraft {
	return {
		key: `s${s.id}`,
		id: s.id,
		name: s.name,
		// A "none" entry gives nothing (rights add up): it is not kept.
		access: s.access.flatMap((e) =>
			e.level === 'none'
				? []
				: [{ principal: { kind: e.principal.kind, id: e.principal.id }, level: e.level }]
		),
		quota: { ...s.quota },
		quotaDraft: quotaDraftOf(s.quota, locale),
		remove: false,
		confirmName: '',
		deleted: s.deletedAt !== null,
		restore: false
	};
}

const entryKey = (e: AccessEntryRequest) => `${e.principal.kind}:${e.principal.id}:${e.level}`;

/** Whether two lists of entries say the same, in any order. */
export function sameAccess(a: readonly AccessEntryRequest[], b: readonly AccessEntryRequest[]) {
	const x = a.map(entryKey).sort();
	const y = b.map(entryKey).sort();
	return x.length === y.length && x.every((k, i) => k === y[i]);
}

/** Adds a person or a group to a list (its level changes when it is there already). */
export function withEntry(
	access: readonly AccessEntryRequest[],
	principal: AccessEntryRequest['principal'],
	level: AccessLevel
): AccessEntryRequest[] {
	const others = access.filter(
		(e) => !(e.principal.kind === principal.kind && e.principal.id === principal.id)
	);
	return [...others, { principal: { ...principal }, level }];
}

export type SpaceStep =
	| { kind: 'create'; key: string; request: CreateTeamSpaceRequest }
	| { kind: 'update'; key: string; id: number; request: UpdateTeamSpaceRequest }
	| { kind: 'delete'; key: string; id: number; confirmName: string }
	| { kind: 'restore'; key: string; id: number };

export function spaceStep(saved: SpaceDraft | undefined, draft: SpaceDraft): SpaceStep | null {
	if (draft.id === null || !saved) {
		if (draft.remove) return null;
		return {
			kind: 'create',
			key: draft.key,
			request: {
				name: draft.name.trim(),
				access: draft.access.map((e) => ({ ...e })),
				...quotaChange(NO_QUOTA, draft.quotaDraft)
			}
		};
	}
	if (draft.deleted)
		return draft.restore ? { kind: 'restore', key: draft.key, id: draft.id } : null;
	if (draft.remove)
		return { kind: 'delete', key: draft.key, id: draft.id, confirmName: draft.confirmName };
	const request: UpdateTeamSpaceRequest = { ...quotaChange(saved.quota, draft.quotaDraft) };
	if (draft.name.trim() !== saved.name) request.name = draft.name.trim();
	if (!sameAccess(draft.access, saved.access))
		request.access = draft.access.map((e) => ({ ...e }));
	return Object.keys(request).length
		? { kind: 'update', key: draft.key, id: draft.id, request }
		: null;
}

/** The steps of a page, deletions first (a name freed can then be taken), creations last. */
export function orderSteps<T extends { kind: string }>(steps: readonly (T | null)[]): T[] {
	const rank = (kind: string) =>
		kind === 'delete' ? 0 : kind === 'create' ? 3 : kind === 'restore' ? 2 : 1;
	return steps.filter((s): s is T => s !== null).sort((a, b) => rank(a.kind) - rank(b.kind));
}

/** The groups of one person on the Users page: the patch, or undefined when unchanged. */
export function userGroupsPatch(
	saved: readonly number[],
	wanted: readonly number[] | undefined
): { groupIds: number[] } | undefined {
	if (!wanted || sameIds(saved, wanted)) return undefined;
	return { groupIds: [...wanted].sort((a, b) => a - b) };
}

/** Whether a quota draft does not read (the page shows the message under it). */
export const quotaInvalid = (d: { quotaDraft: QuotaDraft }) =>
	quotaSettingsOf(d.quotaDraft) === null;
