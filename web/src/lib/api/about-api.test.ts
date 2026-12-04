import { readFileSync } from 'node:fs';
import { describe, expect, it } from 'vitest';
import { createHttpApi } from './client.ts';
import { createMockApi } from './mock.ts';

/*
 * Administration > About against the Go contract: the client asks the route
 * internal/api/server.go registers under /admin, and the JSON names of
 * adminAboutJSON (about_admin.go) are the ones AdminAbout declares and the
 * mock answers. The page tests replace the client, so a typo in the route
 * would only show in front of a person.
 */
const read = (path: string) =>
	readFileSync(new URL(`../../../../${path}`, import.meta.url), 'utf8');

describe('the About route', () => {
	it('is asked with GET on the route the server registers in the admin group', async () => {
		const calls: string[] = [];
		const fetchFn = ((url: string, init: RequestInit) => {
			calls.push(`${String(init.method)} ${url.replace('/api/v1', '')}`);
			return Promise.resolve(
				new Response('{}', { status: 200, headers: { 'Content-Type': 'application/json' } })
			);
		}) as unknown as typeof fetch;
		await createHttpApi(fetchFn).adminAbout();
		expect(calls).toEqual(['GET /admin/about']);

		const server = read('internal/api/server.go');
		const admin = server.slice(server.indexOf('r.Route("/admin"'));
		expect(admin).toContain('r.Get("/about", s.adminAbout)');
		// Registered after the admin group opens, so requireAdmin guards it.
		expect(admin.indexOf('r.Use(s.requireAdmin)')).toBeGreaterThanOrEqual(0);
		expect(admin.indexOf('r.Use(s.requireAdmin)')).toBeLessThan(admin.indexOf('s.adminAbout)'));
	});

	it('uses the JSON names the server sends, in the mock too', async () => {
		const struct = read('internal/api/about_admin.go');
		const body = struct.slice(struct.indexOf('type adminAboutJSON struct {'));
		const names = [...body.slice(0, body.indexOf('\n}')).matchAll(/json:"([^",]+)/g)].map(
			(match) => match[1]
		);
		expect(names.sort()).toEqual(['dataDir', 'schemaVersion', 'updates', 'version']);

		const store = new Map<string, string>();
		const mock = createMockApi({
			latencyMs: 0,
			preset: 'ready',
			storage: {
				getItem: (k) => store.get(k) ?? null,
				setItem: (k, v) => void store.set(k, v)
			}
		});
		expect(Object.keys(await mock.adminAbout()).sort()).toEqual(names);
	});
});
