import type { UpdateUserRequest, User } from '#lib/api/types.ts';
import { updateKey, type Step } from '#lib/forms/users-pending.ts';

/*
 * The sections of the Users page that v0.6 adds, one per issue, each in its
 * own component (components/admin/users/), so that the issues never edit
 * the same lines of the page nor of users-pending.ts (issue #271):
 *  - groups: #272, UserGroupsSection.svelte (`groupIds`);
 *  - quota: #274, UserQuotaSection.svelte (`quota`);
 *  - password: #275, UserPasswordSection.svelte (the account rule, shown
 *    where a password is typed, and `passwordChangeAsked`).
 * A section keeps its own pending changes and hands the page a `UserSection`
 * (bound once, in the page); the page adds them to its count, to the PATCH
 * /admin/users/{id} of each person, and settles or drops them with its own.
 * A section that has nothing to send leaves its binding undefined.
 */

export const USER_SECTIONS = ['groups', 'quota', 'password'] as const;
export type UserSectionId = (typeof USER_SECTIONS)[number];

export interface UserSection {
	/** The number of changes not saved yet. */
	readonly count: number;
	/** What this section adds to the PATCH of one person, or undefined for nothing. */
	patchFor(userId: number): Partial<UpdateUserRequest> | undefined;
	/** The PATCH of these people went through: forget what was sent for them. */
	settle(userIds: readonly number[]): void;
	/** Drops every change. */
	discard(): void;
}

export type UserSections = Partial<Record<UserSectionId, UserSection>>;

const present = (sections: UserSections): UserSection[] =>
	USER_SECTIONS.flatMap((id) => {
		const section = sections[id];
		return section ? [section] : [];
	});

/** The changes all sections hold. */
export function sectionsCount(sections: UserSections): number {
	return present(sections).reduce((sum, section) => sum + section.count, 0);
}

/** What the sections add to one person's PATCH, merged in the order of USER_SECTIONS. */
export function sectionsPatch(sections: UserSections, userId: number): Partial<UpdateUserRequest> {
	return Object.assign({}, ...present(sections).map((section) => section.patchFor(userId) ?? {}));
}

/**
 * The page's steps with the sections' changes: added to the person's
 * update step, or to a new one (after the others) when the page changed
 * nothing else for them. A person being deleted gets nothing; a person
 * being created is not known yet (their sections come after they exist).
 */
export function withSectionSteps(
	steps: readonly Step[],
	users: readonly User[],
	sections: UserSections
): Step[] {
	const deleted = new Set(steps.flatMap((s) => (s.kind === 'delete' ? [s.userId] : [])));
	const out = steps.map((step): Step => {
		if (step.kind !== 'update') return step;
		return { ...step, body: { ...step.body, ...sectionsPatch(sections, step.userId) } };
	});
	const updated = new Set(steps.flatMap((s) => (s.kind === 'update' ? [s.userId] : [])));
	for (const user of users) {
		if (updated.has(user.id) || deleted.has(user.id)) continue;
		const body = sectionsPatch(sections, user.id);
		if (Object.keys(body).length === 0) continue;
		out.push({ key: updateKey(user.id), kind: 'update', userId: user.id, body });
	}
	return out;
}

/** The people whose update step went through (keys of `ApplyResult.done`). */
export function updatedUserIds(steps: readonly Step[], done: readonly string[]): number[] {
	const ok = new Set(done);
	return steps.flatMap((s) => (s.kind === 'update' && ok.has(s.key) ? [s.userId] : []));
}

/** Tells every section which people were saved. */
export function settleSections(sections: UserSections, userIds: readonly number[]): void {
	for (const section of present(sections)) section.settle(userIds);
}

/** Drops the changes of every section. */
export function discardSections(sections: UserSections): void {
	for (const section of present(sections)) section.discard();
}
