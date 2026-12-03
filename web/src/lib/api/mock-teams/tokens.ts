import { ApiError } from '../client.ts';
import type { TokensApi } from '../teams/tokens.ts';
import type { AdminApiToken, ApiToken, ApiTokenScope, FieldErrors, User } from '../types.ts';
import type { MockTeamsContext } from './context.ts';

/*
 * The mock of api.teams.tokens (#276), for `npm run dev:mock` and the tests:
 * the same rules as the contract (types.ts, "Teams: personal API tokens"), kept in memory.
 * This file belongs to #276 alone.
 */

const DAY = 24 * 60 * 60 * 1000;
const KEPT_DEAD = 30 * DAY;
const MAX_ACTIVE = 50;

interface Stored {
	id: number;
	userId: number;
	name: string;
	scope: ApiTokenScope;
	createdAt: number;
	expiresAt: number;
	lastUsedAt: number | null;
	revokedAt: number | null;
}

function iso(ms: number): string {
	return new Date(Math.floor(ms / 1000) * 1000).toISOString().replace('.000Z', 'Z');
}

function newSecret(): string {
	const bytes = new Uint8Array(32);
	crypto.getRandomValues(bytes);
	const b64 = btoa(String.fromCharCode(...bytes))
		.replaceAll('+', '-')
		.replaceAll('/', '_')
		.replace(/=+$/, '');
	return `orrby_${b64}`;
}

function hasControl(s: string): boolean {
	for (const ch of s) {
		const c = ch.codePointAt(0) ?? 0;
		if (c < 0x20 || (c >= 0x7f && c <= 0x9f)) return true;
	}
	return false;
}

export function mockTokens(context: MockTeamsContext): TokensApi {
	let tokens: Stored[] | null = null;
	let nextId = 1;

	// The demo's tokens, made at the first call (the wiring calls nothing).
	function all(): Stored[] {
		if (tokens) return tokens;
		const now = context.now();
		const users = context.users();
		const list: Stored[] = [];
		const add = (
			user: User | undefined,
			name: string,
			scope: ApiTokenScope,
			ageDays: number,
			days: number,
			usedDaysAgo: number | null,
			revokedDaysAgo: number | null = null
		) => {
			if (!user) return;
			const createdAt = now - ageDays * DAY;
			list.push({
				id: nextId++,
				userId: user.id,
				name,
				scope,
				createdAt,
				expiresAt: createdAt + days * DAY,
				lastUsedAt: usedDaysAgo === null ? null : now - usedDaysAgo * DAY,
				revokedAt: revokedDaysAgo === null ? null : now - revokedDaysAgo * DAY
			});
		};
		add(users[0], 'Laptop sync', 'read_write', 20, 90, 0.01);
		add(users[0], 'Backup script', 'read', 60, 365, 1);
		add(users[0], 'Old phone', 'read_write', 100, 90, 12, 5);
		add(users[1], 'Photo import', 'read_write', 3, 30, null);
		tokens = list;
		return list;
	}

	function state(t: Stored, now: number): ApiToken['state'] {
		if (t.revokedAt !== null) return 'revoked';
		return t.expiresAt <= now ? 'expired' : 'active';
	}

	function listed(t: Stored, now: number): boolean {
		if (t.revokedAt !== null && t.revokedAt < now - KEPT_DEAD) return false;
		return t.expiresAt >= now - KEPT_DEAD;
	}

	function view(t: Stored, now: number): ApiToken {
		return {
			id: t.id,
			name: t.name,
			scope: t.scope,
			state: state(t, now),
			createdAt: iso(t.createdAt),
			expiresAt: iso(t.expiresAt),
			lastUsedAt: t.lastUsedAt === null ? null : iso(t.lastUsedAt),
			revokedAt: t.revokedAt === null ? null : iso(t.revokedAt)
		};
	}

	const notFound = () => new ApiError(404, 'not_found', 'No such token');

	return {
		async list() {
			await context.delay();
			const me = context.signedIn();
			const now = context.now();
			return {
				tokens: all()
					.filter((t) => t.userId === me.id && listed(t, now))
					.sort((a, b) => b.id - a.id)
					.map((t) => view(t, now))
			};
		},

		async create(req) {
			await context.delay();
			const me = context.signedIn();
			const now = context.now();
			const name = req.name.trim();
			const fields: FieldErrors = {};
			if (name === '') fields.name = 'required';
			else if (hasControl(name)) fields.name = 'invalid';
			else if ([...name].length > 80) fields.name = 'too_long';
			if (req.scope !== 'read' && req.scope !== 'read_write') fields.scope = 'invalid';
			const days = req.expiresInDays ?? 90;
			if (!Number.isInteger(days) || days < 1) fields.expiresInDays = 'invalid';
			else if (days > 366) fields.expiresInDays = 'too_long';
			if (Object.keys(fields).length > 0) {
				throw new ApiError(422, 'validation', 'Check the fields', { fields });
			}
			const active = all().filter((t) => t.userId === me.id && state(t, now) === 'active');
			if (active.length >= MAX_ACTIVE) {
				throw new ApiError(409, 'tokens_too_many', 'Too many active tokens');
			}
			const stored: Stored = {
				id: nextId++,
				userId: me.id,
				name,
				scope: req.scope,
				createdAt: now,
				expiresAt: now + days * DAY,
				lastUsedAt: null,
				revokedAt: null
			};
			all().push(stored);
			return { token: view(stored, now), secret: newSecret() };
		},

		async revoke(id) {
			await context.delay();
			const me = context.signedIn();
			const t = all().find((x) => x.id === id && x.userId === me.id);
			if (!t) throw notFound();
			t.revokedAt ??= context.now();
		},

		async listAll() {
			await context.delay();
			context.admin();
			const now = context.now();
			const names = new Map(context.users().map((u) => [u.id, u.username]));
			return {
				tokens: all()
					.filter((t) => listed(t, now))
					.sort((a, b) => b.id - a.id)
					.map((t): AdminApiToken => ({
						...view(t, now),
						user: { id: t.userId, username: names.get(t.userId) ?? '' }
					}))
			};
		},

		async revokeAny(id) {
			await context.delay();
			context.admin();
			const t = all().find((x) => x.id === id);
			if (!t) throw notFound();
			t.revokedAt ??= context.now();
		}
	};
}
