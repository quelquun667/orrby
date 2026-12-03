import { describe, expect, it, vi } from 'vitest';
import { ApiError } from '../client.ts';
import { auditQuery, httpAudit } from '../teams/audit.ts';
import type { User } from '../types.ts';
import { AUDIT_PAGE_SIZE, mockAudit } from './audit.ts';
import type { MockTeamsContext } from './context.ts';

const NOW = Date.parse('2026-11-25T12:00:00Z');

function user(id: number, username: string): User {
	return { id, username, isAdmin: id === 1 } as User;
}

function setup(admin = true) {
	const context: MockTeamsContext = {
		delay: async () => {},
		now: () => NOW,
		users: () => [user(1, 'alex'), user(2, 'camille'), user(3, 'sam')],
		signedIn: () => user(1, 'alex'),
		admin: () => {
			if (!admin) throw new ApiError(403, 'forbidden', 'Not an administrator.');
			return user(1, 'alex');
		}
	};
	return mockAudit(context);
}

describe('the mock of the audit log', () => {
	it('lists the newest first, 100 a page, and the next page by `before` without gap or repeat', async () => {
		const audit = setup();
		const first = await audit.list({});
		expect(first.events).toHaveLength(AUDIT_PAGE_SIZE);
		expect(first.nextBefore).not.toBeNull();
		const times = first.events.map((e) => Date.parse(e.at));
		expect(times).toEqual([...times].sort((a, b) => b - a));
		const second = await audit.list({ before: first.nextBefore });
		const ids = [...first.events, ...second.events].map((e) => e.id);
		expect(new Set(ids).size).toBe(ids.length);
		expect(Math.max(...second.events.map((e) => e.id))).toBeLessThan(first.nextBefore ?? 0);
		expect(second.nextBefore).toBeNull();
	});

	it('covers every area of the log', async () => {
		const audit = setup();
		const all = [];
		let before: number | null = null;
		do {
			const page = await audit.list({ before });
			all.push(...page.events);
			before = page.nextBefore;
		} while (before !== null);
		const areas = new Set(all.map((e) => e.action.split('.')[0]));
		expect([...areas].sort()).toEqual(
			[
				'addon',
				'auth',
				'group',
				'link',
				'mount',
				'node',
				'setting',
				'space',
				'storage',
				'token',
				'upload',
				'user'
			].sort()
		);
	});

	it('filters by person, area, space and period', async () => {
		const audit = setup();
		const sam = await audit.list({ actor: 3, area: 'upload' });
		expect(sam.events.length).toBeGreaterThan(0);
		expect(sam.events.every((e) => e.actor?.id === 3 && e.action.startsWith('upload.'))).toBe(
			true
		);
		const rh = await audit.list({ space: 501 });
		expect(rh.events.length).toBeGreaterThan(0);
		expect(rh.events.every((e) => e.space?.id === 501)).toBe(true);
		const day = await audit.list({ from: '2026-11-25', to: '2026-11-26' });
		expect(day.events.length).toBeGreaterThan(0);
		expect(day.events.every((e) => e.at.startsWith('2026-11-25'))).toBe(true);
		expect((await audit.list({ from: '2030-01-01' })).events).toEqual([]);
	});

	it('refuses a filter that does not parse', async () => {
		const audit = setup();
		for (const filter of [
			{ from: 'yesterday' },
			{ to: '2026-13-45x' },
			{ area: 'robots' as never }
		]) {
			await expect(audit.list(filter)).rejects.toMatchObject({
				status: 422,
				code: 'validation'
			});
		}
	});

	it('is for administrators only', async () => {
		const audit = setup(false);
		await expect(audit.list({})).rejects.toMatchObject({ status: 403 });
		await expect(audit.getSettings()).rejects.toMatchObject({ status: 403 });
		await expect(audit.saveSettings({ retentionDays: 90 })).rejects.toMatchObject({
			status: 403
		});
	});

	it('waits 7 days before a lowered retention, and raises it at once', async () => {
		const audit = setup();
		const lowered = await audit.saveSettings({ retentionDays: 30 });
		expect(lowered).toMatchObject({ retentionDays: 30, inForceDays: 180 });
		expect(lowered.pendingFrom).toBeTruthy();
		expect(await audit.saveSettings({ retentionDays: 400 })).toMatchObject({
			retentionDays: 400,
			inForceDays: 400,
			pendingFrom: null
		});
	});

	it('keeps a retention from 30 to 3650 days and refuses the rest with the field', async () => {
		const audit = setup();
		expect(await audit.getSettings()).toMatchObject({ retentionDays: 180, pendingFrom: null });
		for (const days of [30, 3650, 365]) {
			expect(await audit.saveSettings({ retentionDays: days })).toMatchObject({
				retentionDays: days
			});
			expect(await audit.getSettings()).toMatchObject({ retentionDays: days });
		}
		for (const days of [29, 3651, 0, -5, 90.5, Number.NaN]) {
			const error = await audit
				.saveSettings({ retentionDays: days })
				.catch((e: unknown) => e);
			expect(error).toBeInstanceOf(ApiError);
			expect((error as ApiError).status).toBe(422);
			expect((error as ApiError).fields).toEqual({ retentionDays: 'invalid' });
		}
		// A refused value changes nothing.
		expect(await audit.getSettings()).toMatchObject({ retentionDays: 365 });
	});
});

describe('the HTTP calls of the audit log', () => {
	it('leaves out the empty filters and keeps the others', () => {
		expect(auditQuery({})).toBe('');
		expect(auditQuery({ actor: null, area: '', space: null, from: '', to: '' })).toBe('');
		expect(
			auditQuery({ actor: 3, area: 'node', space: 501, from: '2026-11-01', to: '2026-12-01' })
		).toBe('?actor=3&area=node&space=501&from=2026-11-01&to=2026-12-01');
		expect(auditQuery({ before: 42 })).toBe('?before=42');
	});

	it('reads a page, sends the filters and the cursor, and builds the CSV link without the cursor', async () => {
		const request = vi.fn(async () => ({ events: [], nextBefore: null }));
		const audit = httpAudit(request as never);
		await audit.list({ area: 'auth', before: 120 });
		expect(request).toHaveBeenCalledWith('GET', '/admin/audit?area=auth&before=120');
		expect(audit.csvUrl({ area: 'auth', before: 120, actor: 2 })).toBe(
			'/api/v1/admin/audit.csv?actor=2&area=auth'
		);
		expect(audit.csvUrl({})).toBe('/api/v1/admin/audit.csv');
		await audit.saveSettings({ retentionDays: 90 });
		expect(request).toHaveBeenLastCalledWith('PATCH', '/admin/audit/settings', {
			retentionDays: 90
		});
		await audit.getSettings();
		expect(request).toHaveBeenLastCalledWith('GET', '/admin/audit/settings');
	});
});
