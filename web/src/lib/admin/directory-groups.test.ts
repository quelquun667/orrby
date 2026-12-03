import { describe, expect, it } from 'vitest';
import type { Group } from '#lib/api/types.ts';
import { groupGoneFromDirectory } from './directory-users.ts';

const group = (over: Partial<Group>): Group =>
	({ id: 1, name: 'Compta', source: 'ldap', memberCount: 0, createdAt: '', ...over }) as Group;

describe('a group the directory no longer lists (#306)', () => {
	it('is flagged only when synced and missing', () => {
		expect(
			groupGoneFromDirectory(group({ directoryMissingSince: '2026-11-25T10:00:00Z' }))
		).toBe(true);
		expect(groupGoneFromDirectory(group({}))).toBe(false);
		expect(
			groupGoneFromDirectory(
				group({ source: 'local', directoryMissingSince: '2026-11-25T10:00:00Z' })
			)
		).toBe(false);
	});
});
