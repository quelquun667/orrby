import { describe, expect, it } from 'vitest';
import { ApiError } from '../client.ts';
import { httpTokens } from '../teams/tokens.ts';
import type { User } from '../types.ts';
import type { MockTeamsContext } from './context.ts';
import { mockTokens } from './tokens.ts';

/* The client and the mock of api.teams.tokens (#276), against the contract. */

const DAY = 24 * 60 * 60 * 1000;

function env(signedIn: 'admin' | 'alex' = 'alex') {
	let now = Date.UTC(2026, 10, 25, 12);
	const users = [
		{ id: 1, username: 'admin', isAdmin: true },
		{ id: 2, username: 'alex', isAdmin: false }
	] as unknown as User[];
	const me = users[signedIn === 'admin' ? 0 : 1];
	const context: MockTeamsContext = {
		delay: async () => {},
		now: () => now,
		users: () => users,
		signedIn: () => me,
		admin: () => {
			if (me.username !== 'admin')
				throw new ApiError(403, 'forbidden', 'Administrators only');
			return me;
		}
	};
	return { tokens: mockTokens(context), advance: (ms: number) => (now += ms) };
}

async function code(p: Promise<unknown>): Promise<string> {
	try {
		await p;
	} catch (err) {
		return err instanceof ApiError ? `${err.status} ${err.code}` : String(err);
	}
	return 'ok';
}

describe('httpTokens', () => {
	it('calls the routes of the contract', async () => {
		const calls: unknown[][] = [];
		const api = httpTokens(async <T>(...args: unknown[]) => {
			calls.push(args);
			return undefined as T;
		});
		await api.list();
		await api.create({ name: 'a', scope: 'read' });
		await api.revoke(3);
		await api.listAll();
		await api.revokeAny(4);
		expect(calls).toEqual([
			['GET', '/account/tokens'],
			['POST', '/account/tokens', { name: 'a', scope: 'read' }],
			['DELETE', '/account/tokens/3'],
			['GET', '/admin/tokens'],
			['DELETE', '/admin/tokens/4']
		]);
	});
});

describe('mockTokens', () => {
	it('shows the secret once, in the format of the contract, 90 days by default', async () => {
		const { tokens } = env();
		const created = await tokens.create({ name: '  sync  ', scope: 'read' });
		expect(created.secret).toMatch(/^orrby_[A-Za-z0-9_-]{43}$/);
		expect(created.token.name).toBe('sync');
		expect(Date.parse(created.token.expiresAt) - Date.parse(created.token.createdAt)).toBe(
			90 * DAY
		);
		expect(JSON.stringify(await tokens.list())).not.toContain(created.secret);
	});

	it('checks the fields as the server does', async () => {
		const { tokens } = env();
		const fields = async (req: Parameters<typeof tokens.create>[0]) => {
			try {
				await tokens.create(req);
			} catch (err) {
				return (err as ApiError).fields;
			}
			return undefined;
		};
		expect(await fields({ name: ' ', scope: 'read' })).toEqual({ name: 'required' });
		expect(await fields({ name: 'é'.repeat(81), scope: 'read' })).toEqual({ name: 'too_long' });
		expect(await fields({ name: 'a\u0007', scope: 'read' })).toEqual({ name: 'invalid' });
		expect(await fields({ name: 'a', scope: 'write' as 'read' })).toEqual({ scope: 'invalid' });
		expect(await fields({ name: 'a', scope: 'read', expiresInDays: 0 })).toEqual({
			expiresInDays: 'invalid'
		});
		expect(await fields({ name: 'a', scope: 'read', expiresInDays: 367 })).toEqual({
			expiresInDays: 'too_long'
		});
		expect(
			await fields({ name: 'é'.repeat(80), scope: 'read', expiresInDays: 366 })
		).toBeUndefined();
	});

	it('keeps 50 active tokens at most', async () => {
		const { tokens } = env();
		let first = 0;
		const seeded = (await tokens.list()).tokens.filter((t) => t.state === 'active').length;
		for (let i = seeded; i < 50; i++) {
			const t = await tokens.create({ name: `t${i}`, scope: 'read' });
			first ||= t.token.id;
		}
		expect(await code(tokens.create({ name: 'one more', scope: 'read' }))).toBe(
			'409 tokens_too_many'
		);
		await tokens.revoke(first);
		expect(await code(tokens.create({ name: 'one more', scope: 'read' }))).toBe('ok');
	});

	it("revokes one's own only, and keeps a dead token listed 30 days", async () => {
		const { tokens, advance } = env();
		const mine = await tokens.create({ name: 'mine', scope: 'read' });
		const others = (await env('admin').tokens.listAll()).tokens;
		expect(others.length).toBeGreaterThan(0);
		await tokens.revoke(mine.token.id);
		const listed = (await tokens.list()).tokens.find((t) => t.id === mine.token.id);
		expect(listed?.state).toBe('revoked');
		expect(await code(tokens.revoke(9999))).toBe('404 not_found');
		advance(31 * DAY);
		expect((await tokens.list()).tokens.some((t) => t.id === mine.token.id)).toBe(false);
	});

	it("lists and revokes everyone's tokens for an administrator only", async () => {
		expect(await code(env('alex').tokens.listAll())).toBe('403 forbidden');
		const { tokens } = env('admin');
		const all = (await tokens.listAll()).tokens;
		const alexs = all.find((t) => t.user.username === 'alex' && t.state === 'active');
		expect(alexs).toBeDefined();
		await tokens.revokeAny(alexs?.id ?? 0);
		const after = (await tokens.listAll()).tokens.find((t) => t.id === alexs?.id);
		expect(after?.state).toBe('revoked');
		expect(await code(tokens.revokeAny(9999))).toBe('404 not_found');
	});
});
