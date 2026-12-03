import { describe, expect, it } from 'vitest';
import { isPublicLinkPath, routeFor, safeNext } from './guard.ts';

const admin = { isAdmin: true };
const member = { isAdmin: false };

describe('routeFor', () => {
	it('sends everything to /setup while setup is not done', () => {
		expect(routeFor('/', false, null)).toBe('/setup');
		expect(routeFor('/login', false, null)).toBe('/setup');
		expect(routeFor('/admin/users', false, null)).toBe('/setup');
		expect(routeFor('/setup', false, null)).toBeNull();
	});

	it('sends /setup away once setup is done', () => {
		expect(routeFor('/setup', true, admin)).toBe('/');
		expect(routeFor('/setup', true, null)).toBe('/login');
	});

	it('sends visitors without a session to /login and keeps where they wanted to go', () => {
		expect(routeFor('/', true, null)).toBe('/login');
		expect(routeFor('/admin/users', true, null)).toBe('/login?next=%2Fadmin%2Fusers');
		expect(routeFor('/docs?folder=a&x=1', true, null)).toBe(
			'/login?next=%2Fdocs%3Ffolder%3Da%26x%3D1'
		);
		expect(routeFor('/login', true, null)).toBeNull();
		expect(routeFor('/login?next=%2Fadmin', true, null)).toBeNull();
	});

	it('sends a signed-in person away from /login, back to where they were going', () => {
		expect(routeFor('/login', true, member)).toBe('/');
		expect(routeFor('/login?next=%2Fadmin%2Fusers', true, admin)).toBe('/admin/users');
		expect(routeFor('/login?next=https%3A%2F%2Fevil.example', true, admin)).toBe('/');
		expect(routeFor('/login?next=%2F%2Fevil.example', true, admin)).toBe('/');
	});

	it('keeps /admin for admins', () => {
		expect(routeFor('/admin/users', true, admin)).toBeNull();
		expect(routeFor('/admin', true, admin)).toBeNull();
		expect(routeFor('/admin/users', true, member)).toBe('/');
		expect(routeFor('/admin', true, member)).toBe('/');
		expect(routeFor('/administrator', true, member)).toBeNull();
	});

	it('never guards /dev/ui', () => {
		expect(routeFor('/dev/ui', false, null)).toBeNull();
		expect(routeFor('/dev/ui', true, null)).toBeNull();
		expect(routeFor('/dev/ui/', true, member)).toBeNull();
	});

	it('never guards the visitor page of a link', () => {
		expect(routeFor('/s/AAAAAAAAAAAAAAAAAAAAAA', false, null)).toBeNull();
		expect(routeFor('/s/AAAAAAAAAAAAAAAAAAAAAA', true, null)).toBeNull();
		expect(routeFor('/s/demo-folder/', true, member)).toBeNull();
		// Only one segment of token characters: anything else is guarded.
		expect(routeFor('/s/', true, null)).toBe('/login?next=%2Fs%2F');
		expect(routeFor('/s/a/b', true, null)).toBe('/login?next=%2Fs%2Fa%2Fb');
		expect(isPublicLinkPath('/s/a.b')).toBe(false);
		expect(isPublicLinkPath('/share/abc')).toBe(false);
	});

	it('lets a signed-in person reach the app', () => {
		expect(routeFor('/', true, member)).toBeNull();
		expect(routeFor('/anything/else', true, member)).toBeNull();
	});

	it('ignores a trailing slash', () => {
		expect(routeFor('/setup/', false, null)).toBeNull();
		expect(routeFor('/login/', true, null)).toBeNull();
	});
});

describe('safeNext', () => {
	it('accepts a local path with its query', () => {
		expect(safeNext('/admin/users')).toBe('/admin/users');
		expect(safeNext('/docs?folder=a')).toBe('/docs?folder=a');
	});

	it.each([
		null,
		undefined,
		'',
		'admin',
		'//evil.example',
		'https://evil.example',
		'/\\evil',
		// URL parsing drops tabs and line breaks: these become "//evil.example".
		'/\t/evil.example',
		'/\n/evil.example',
		'/\r/evil.example',
		'/\\/evil.example'
	])('refuses %j', (value) => {
		expect(safeNext(value)).toBeNull();
	});

	it('refuses the pages that would bounce again', () => {
		expect(safeNext('/login')).toBeNull();
		expect(safeNext('/setup?x=1')).toBeNull();
	});
});
