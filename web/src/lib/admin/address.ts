/*
 * Orrby's address (#95), as pure functions: what the screens show, whether a
 * page is on the address the server accepts, and what the confirmation of a
 * change must warn about. Nothing here reads the page or calls the API.
 */

/** What `GET /auth/me` says: the address in effect, "" when there is none. */
export interface AddressSource {
	baseUrl?: string;
}

/** Where a page is open: the part of `location` these functions read. */
export interface PageLocation {
	origin: string;
}

/**
 * The address to show people (CalDAV, WebDAV): the one the server is set to,
 * else the one the page was opened with.
 */
export function serverAddress(me: AddressSource, loc: PageLocation): string {
	return me.baseUrl ? me.baseUrl : loc.origin;
}

/** The host (with its port) of an address, for a form that asks for "server". */
export function addressHost(address: string): string {
	try {
		return new URL(address).host;
	} catch {
		return address;
	}
}

/** True when the address starts with "http://" (the scheme is read case-insensitively). */
export function isHttp(address: string): boolean {
	return /^http:\/\//i.test(address);
}

/** True when the address starts with "https://". */
export function isHttps(address: string): boolean {
	return /^https:\/\//i.test(address);
}

/** The default port of each scheme: a browser leaves it out of `Origin`. */
const DEFAULT_PORT = { http: 80, https: 443 } as const;

/** scheme, host (an IPv6 one keeps its brackets) and what follows the first colon after it, if anything. */
const ADDRESS_SHAPE = /^(https?):\/\/([^/?#@:[\]]+|\[[^/?#@\]]*\])(?::([^/?#@]*))?$/i;

/**
 * What a person typed, tidied the way the server keeps it (the same rule as
 * `config.ParseBaseURL`): no spaces around, no closing slash, the scheme in
 * lower case, an empty port (`host:`) and the leading zeros of a port gone
 * (`:0443`), and the default port of the scheme left out, because that is
 * how a browser writes `Origin`. What cannot be read as an address (a port
 * out of 1 to 65535, a zone in an IPv6 address, no host) comes back as
 * typed: `addressInvalid` refuses it.
 */
export function normalizeAddress(text: string): string {
	const typed = text.trim().replace(/\/+$/, '');
	const shape = ADDRESS_SHAPE.exec(typed);
	if (!shape) return typed;
	const scheme = shape[1].toLowerCase() as 'http' | 'https';
	const host = shape[2];
	const port = shape[3] ?? '';
	if (port === '') return `${scheme}://${host}`;
	if (!/^\d+$/.test(port)) return typed;
	const number = Number(port);
	if (number < 1 || number > 65535) return typed;
	return number === DEFAULT_PORT[scheme]
		? `${scheme}://${host}`
		: `${scheme}://${host}:${number}`;
}

/**
 * Whether the server would refuse this address (422): http or https, a host,
 * no user, no path, no query, no fragment, a port from 1 to 65535 (or none),
 * no zone in an IPv6 address (`%eth0`: no browser writes it in `Origin`). An
 * empty text is valid (it clears).
 */
export function addressInvalid(text: string): boolean {
	const typed = normalizeAddress(text);
	if (typed === '') return false;
	if (!ADDRESS_SHAPE.test(typed)) return true;
	let url: URL;
	try {
		url = new URL(typed);
	} catch {
		return true;
	}
	const port = ADDRESS_SHAPE.exec(typed)![3];
	if (port !== undefined && (!/^\d+$/.test(port) || Number(port) < 1 || Number(port) > 65535)) {
		return true;
	}
	return (
		url.hostname === '' ||
		url.hostname.includes('%') ||
		url.username !== '' ||
		url.password !== '' ||
		(url.pathname !== '/' && url.pathname !== '') ||
		url.search !== '' ||
		url.hash !== '' ||
		/[?#%]/.test(typed)
	);
}

/**
 * True when a page opened at `origin` is not on the address `base`, by the
 * server's own rule (originAllowed in internal/api/netsec.go): the same host
 * and the same scheme, or an http address reached over https (a proxy that
 * ends TLS: an upgrade, never a downgrade). No address, or one that cannot be
 * read, accepts any page.
 */
export function addressMismatch(base: string, origin: string): boolean {
	if (base === '') return false;
	let b: URL;
	try {
		b = new URL(base);
	} catch {
		return false;
	}
	let o: URL;
	try {
		o = new URL(origin);
	} catch {
		return true;
	}
	if (o.host.toLowerCase() !== b.host.toLowerCase()) return true;
	if (o.protocol === b.protocol) return false;
	return !(b.protocol === 'http:' && o.protocol === 'https:');
}

/** What the confirmation of a change tells, and the field under the address (`http_features`). */
export type AddressWarning =
	| 'http_features'
	| 'other_page'
	| 'https_from_http'
	| 'entering_https'
	| 'sso_redirect'
	| 'leaving_https';

/**
 * The warnings of an address about to be saved, in the order they are shown.
 * `address` is what is typed (tidied or not), `pageOrigin` where this page is
 * open, `current` the address in effect now, `ssoOn` whether the single
 * sign-on component is added. Clearing the address warns of nothing but the
 * https it leaves. An https address after none or an http one renames the
 * session cookie (`__Host-`), and a session opened since 1.0 is not read
 * under its old name: behind a proxy Orrby is not told of, people signed in
 * over https may have to sign in again once (`entering_https`); from an
 * http page, `https_from_http` already says more.
 */
export function addressWarnings(
	address: string,
	pageOrigin: string,
	current: string,
	ssoOn: boolean
): AddressWarning[] {
	const next = normalizeAddress(address);
	const warnings: AddressWarning[] = [];
	if (isHttp(next)) warnings.push('http_features');
	if (next !== '') {
		if (addressMismatch(next, pageOrigin)) warnings.push('other_page');
		if (isHttps(next) && /^http:/i.test(pageOrigin)) warnings.push('https_from_http');
		else if (isHttps(next) && !isHttps(current)) warnings.push('entering_https');
	}
	if (isHttps(current) && !isHttps(next)) warnings.push('leaving_https');
	if (ssoOn && next !== '' && next !== current) warnings.push('sso_redirect');
	return warnings;
}

/** The address a provider of single sign-on must send people back to. */
export function ssoCallback(address: string): string {
	return `${normalizeAddress(address)}/api/v1/auth/sso/callback`;
}

/** The two commands that clear the saved address on the server. */
export const RESET_COMMAND = 'orrby admin reset-address';
export const RESET_COMMAND_DOCKER = 'docker exec orrby orrby admin reset-address';
