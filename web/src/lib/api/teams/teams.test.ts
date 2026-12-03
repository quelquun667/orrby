import { describe, expect, it, vi } from 'vitest';
import { createMockTeams } from '../mock-teams/index.ts';
import { createHttpTeams, TEAMS_PARTS } from './index.ts';

/*
 * The wiring of `api.teams` (issue #271): each issue of v0.6 has its part,
 * in its own file, in the HTTP client and in the mock alike.
 */
describe('api.teams', () => {
	const fail = () => {
		throw new Error('not called');
	};
	const context = { delay: fail, now: () => 0, users: () => [], signedIn: fail, admin: fail };

	it('has one part per issue in the HTTP client, and nothing calls the server while wiring', () => {
		const request = vi.fn();
		const teams = createHttpTeams(request);
		expect(Object.keys(teams).sort()).toEqual([...TEAMS_PARTS].sort());
		expect(request).not.toHaveBeenCalled();
	});

	it('has the same parts in the mock', () => {
		expect(Object.keys(createMockTeams(context)).sort()).toEqual([...TEAMS_PARTS].sort());
	});

	it.each(TEAMS_PARTS)('gives the part %s an object of its own', (part) => {
		expect(createHttpTeams(vi.fn())[part]).toBeTypeOf('object');
		expect(createMockTeams(context)[part]).toBeTypeOf('object');
	});
});
