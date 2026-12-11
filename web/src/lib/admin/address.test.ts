import { describe, expect, it } from 'vitest';
import {
	addressHost,
	addressInvalid,
	addressMismatch,
	addressWarnings,
	normalizeAddress,
	serverAddress,
	ssoCallback
} from './address.ts';

/* Orrby's address (#95): the rules the web shares with the server (originAllowed in internal/api/netsec.go). */

describe('serverAddress', () => {
	it('gives the address Orrby is set to, else the page', () => {
		const loc = { origin: 'http://192.168.1.5:8080' };
		expect(serverAddress({ baseUrl: 'https://files.example.com' }, loc)).toBe(
			'https://files.example.com'
		);
		expect(serverAddress({ baseUrl: '' }, loc)).toBe('http://192.168.1.5:8080');
		expect(serverAddress({}, loc)).toBe('http://192.168.1.5:8080');
	});

	it('names the host with its port', () => {
		expect(addressHost('https://files.example.com')).toBe('files.example.com');
		expect(addressHost('http://192.168.1.5:8080')).toBe('192.168.1.5:8080');
	});
});

describe('addressMismatch (W5: base http, page https is allowed)', () => {
	it('accepts any page without an address', () => {
		expect(addressMismatch('', 'https://anything.example')).toBe(false);
	});

	it('accepts the same host and scheme, whatever the case', () => {
		expect(addressMismatch('https://files.example.com', 'https://files.example.com')).toBe(
			false
		);
		expect(addressMismatch('https://Files.Example.com', 'https://files.example.com')).toBe(
			false
		);
	});

	it('refuses another host, another port, another scheme', () => {
		expect(addressMismatch('https://files.example.com', 'https://other.example.com')).toBe(
			true
		);
		expect(addressMismatch('http://192.168.1.5:8080', 'http://192.168.1.5:9090')).toBe(true);
		expect(addressMismatch('https://files.example.com', 'http://files.example.com')).toBe(true);
	});

	it('accepts an http address reached over https (a proxy that ends TLS), never the opposite', () => {
		expect(addressMismatch('http://files.example.com', 'https://files.example.com')).toBe(
			false
		);
		expect(addressMismatch('https://files.example.com', 'http://files.example.com')).toBe(true);
	});

	it('takes an origin it cannot read for another address', () => {
		expect(addressMismatch('https://files.example.com', 'null')).toBe(true);
	});
});

describe('addressInvalid', () => {
	it('accepts what the server accepts', () => {
		for (const text of [
			'',
			'  ',
			'https://files.example.com',
			'http://192.168.1.5:8080',
			'https://files.example.com/',
			' https://files.example.com '
		]) {
			expect(addressInvalid(text), text).toBe(false);
		}
	});

	it('refuses a path, a query, a fragment, a user, another scheme, no host', () => {
		for (const text of [
			'https://files.example.com/orrby',
			'https://files.example.com?x=1',
			'https://files.example.com#top',
			'https://alex:pw@files.example.com',
			'ftp://files.example.com',
			'files.example.com',
			'https://',
			'https:///path'
		]) {
			expect(addressInvalid(text), text).toBe(true);
		}
	});

	it('tidies what is typed', () => {
		expect(normalizeAddress('  https://files.example.com/ ')).toBe('https://files.example.com');
	});

	// The same rule as config.ParseBaseURL: what no browser sends as `Origin` is not kept as typed.
	it('A1: leaves out an empty port, the leading zeros of a port and the default port', () => {
		const same: [string, string][] = [
			['https://files.example.com:', 'https://files.example.com'],
			['https://files.example.com:0443', 'https://files.example.com'],
			['https://files.example.com:443', 'https://files.example.com'],
			['http://files.example.com:80/', 'http://files.example.com'],
			['http://files.example.com:0080', 'http://files.example.com'],
			['http://192.168.1.5:08080', 'http://192.168.1.5:8080'],
			['https://files.example.com:80', 'https://files.example.com:80'],
			['HTTPS://files.example.com', 'https://files.example.com'],
			['https://[2001:db8::1]:443', 'https://[2001:db8::1]'],
			['http://[::1]:8080', 'http://[::1]:8080']
		];
		for (const [typed, kept] of same) expect(normalizeAddress(typed), typed).toBe(kept);
	});

	it('A1: leaves a port out of 1 to 65535 as typed, for addressInvalid to refuse', () => {
		for (const typed of [
			'https://files.example.com:0',
			'https://files.example.com:00',
			'https://files.example.com:65536'
		]) {
			expect(normalizeAddress(typed), typed).toBe(typed);
		}
	});

	it('A1: refuses a port out of 1 to 65535 and a zone in an IPv6 address', () => {
		for (const text of [
			'https://files.example.com:0',
			'https://files.example.com:00',
			'https://files.example.com:65536',
			'https://files.example.com:99999',
			'https://files.example.com:80a',
			'https://files.example.com:-1',
			'http://[fe80::1%25eth0]:8080',
			'http://[fe80::1%eth0]:8080'
		]) {
			expect(addressInvalid(text), text).toBe(true);
		}
		for (const text of [
			'https://files.example.com:',
			'https://files.example.com:0443',
			'https://files.example.com:65535',
			'https://files.example.com:1'
		]) {
			expect(addressInvalid(text), text).toBe(false);
		}
	});

	it('A1: what is sent is what the server keeps, so the page and the window agree', () => {
		const sent = normalizeAddress('https://files.example.com:');
		expect(sent).toBe('https://files.example.com');
		expect(addressMismatch(sent, 'https://files.example.com')).toBe(false);
		expect(
			addressWarnings(
				'https://files.example.com:0443',
				'https://files.example.com',
				'',
				false
			)
		).toEqual(['entering_https']);
	});
});

describe('addressWarnings', () => {
	const page = 'http://192.168.1.5:8080';

	it('warns that http cannot install Orrby as an app, and not for https', () => {
		expect(addressWarnings('http://192.168.1.5:8080', page, '', false)).toEqual([
			'http_features'
		]);
		expect(
			addressWarnings('https://files.example.com', 'https://files.example.com', '', false)
		).not.toContain('http_features');
	});

	it('W6: warns when the page is not at the address', () => {
		expect(
			addressWarnings('https://files.example.com', 'https://files.example.com', '', false)
		).not.toContain('other_page');
		expect(
			addressWarnings('https://files.example.com', 'https://192.168.1.5', '', false)
		).toContain('other_page');
	});

	it('warns when an https address is saved from an http page', () => {
		expect(addressWarnings('https://files.example.com', page, '', false)).toEqual([
			'other_page',
			'https_from_http'
		]);
		expect(addressWarnings('https://192.168.1.5:8080', page, '', false)).toContain(
			'https_from_http'
		);
	});

	it('warns of signing in again once when an https address follows none or an http one', () => {
		const https = 'https://files.example.com';
		expect(addressWarnings(https, https, '', false)).toEqual(['entering_https']);
		expect(addressWarnings(https, https, 'http://192.168.1.5:8080', false)).toEqual([
			'entering_https'
		]);
		// Already https: nothing changes for the cookies.
		expect(addressWarnings(https, https, 'https://old.example.com', false)).toEqual([]);
		// From an http page, https_from_http says more.
		expect(addressWarnings(https, page, '', false)).not.toContain('entering_https');
		expect(addressWarnings('http://192.168.1.5:8080', page, '', false)).not.toContain(
			'entering_https'
		);
	});

	it('warns when an https address is left, by another address or by clearing it', () => {
		expect(
			addressWarnings('http://192.168.1.5:8080', page, 'https://files.example.com', false)
		).toContain('leaving_https');
		expect(addressWarnings('', page, 'https://files.example.com', false)).toEqual([
			'leaving_https'
		]);
		expect(
			addressWarnings(
				'https://other.example.com',
				'https://other.example.com',
				'https://files.example.com',
				false
			)
		).not.toContain('leaving_https');
	});

	it('names the callback of single sign-on when the component is added and the address changes', () => {
		expect(
			addressWarnings('https://files.example.com', 'https://files.example.com', '', true)
		).toEqual(['entering_https', 'sso_redirect']);
		expect(
			addressWarnings(
				'https://files.example.com',
				'https://files.example.com',
				'https://files.example.com',
				true
			)
		).toEqual([]);
		expect(addressWarnings('', page, '', true)).toEqual([]);
		expect(ssoCallback('https://files.example.com/')).toBe(
			'https://files.example.com/api/v1/auth/sso/callback'
		);
	});

	it('warns of nothing when the field is cleared from nothing', () => {
		expect(addressWarnings('', page, '', false)).toEqual([]);
	});
});
