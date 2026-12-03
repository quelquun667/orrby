import {
	checkPassword,
	linkRule,
	missingKinds as kindsMissing,
	type PasswordKind
} from '#lib/auth/rules.ts';
import type {
	CreateLinkRequest,
	PasswordRule,
	FieldErrors,
	LinkKind,
	ShareLink,
	UpdateLinkRequest
} from '#lib/api/types.ts';

/*
 * The options of a link as the Share dialog holds them, and how they become a
 * request. Pure functions on plain data: the dialog only wires them. The
 * rules are those of `CreateLinkRequest` in types.ts, found in the browser
 * first so that the usual mistake is told before the server is asked.
 */

export type ExpiryChoice = '1d' | '7d' | '30d' | 'date' | 'never';

export const DAY_MS = 24 * 60 * 60 * 1000;
/** The default shortest link password; the rule the server holds may ask more (linkRule). */
export const PASSWORD_MIN = 8;
export const PASSWORD_MAX = 256;
export const COUNT_MAX = 1_000_000;
export const MIB = 1024 * 1024;
export const BYTES_MAX = 1024 ** 4;
/** At most ten years away, as the server counts them. */
export const EXPIRY_MAX_MS = 3653 * DAY_MS;

/*
 * The kinds of character and the rule are those of accounts and links alike
 * (#lib/auth/rules.ts, auth.CheckPassword on the server); the links' rule is
 * the one the server holds (linkRule), 8 characters with the four kinds by
 * default.
 */
export type { PasswordKind } from '#lib/auth/rules.ts';

/** The kinds the links' rule asks for and a password lacks, in the order of the rule. */
export function missingKinds(password: string, rule: PasswordRule = linkRule()): PasswordKind[] {
	return kindsMissing(password, rule);
}

/** Whether a link password holds each kind of character the links' rule asks for. */
export function passwordStrong(password: string, rule: PasswordRule = linkRule()): boolean {
	return missingKinds(password, rule).length === 0;
}

export interface LinkForm {
	kind: LinkKind;
	expiry: ExpiryChoice;
	/** `YYYY-MM-DD`, in the person's time zone, for `expiry` "date". */
	date: string;
	/** A password is asked of visitors. When editing, an empty field keeps the one set. */
	passwordOn: boolean;
	password: string;
	/** share: stop after this many downloads. */
	limitDownloads: boolean;
	downloads: string;
	/** drop: stop after this many files. */
	limitFiles: boolean;
	files: string;
	/** drop: refuse a file larger than this many MiB. */
	limitSize: boolean;
	sizeMib: string;
}

export function emptyForm(kind: LinkKind = 'share'): LinkForm {
	return {
		kind,
		expiry: '7d',
		date: '',
		passwordOn: false,
		password: '',
		limitDownloads: false,
		downloads: '10',
		limitFiles: false,
		files: '10',
		limitSize: false,
		sizeMib: '100'
	};
}

/** `YYYY-MM-DD` of a moment, in the local time zone. */
export function localDate(at: Date): string {
	const pad = (n: number) => String(n).padStart(2, '0');
	return `${at.getFullYear()}-${pad(at.getMonth() + 1)}-${pad(at.getDate())}`;
}

/** The form of an existing link, to edit it. */
export function formFromLink(link: ShareLink): LinkForm {
	const form = emptyForm(link.kind);
	if (link.expiresAt === null) form.expiry = 'never';
	else {
		form.expiry = 'date';
		form.date = localDate(new Date(link.expiresAt));
	}
	form.passwordOn = link.hasPassword;
	if (link.maxDownloads !== null) {
		form.limitDownloads = true;
		form.downloads = String(link.maxDownloads);
	}
	if (link.maxFiles !== null) {
		form.limitFiles = true;
		form.files = String(link.maxFiles);
	}
	if (link.maxFileBytes !== null) {
		form.limitSize = true;
		form.sizeMib = String(Math.round((link.maxFileBytes / MIB) * 100) / 100);
	}
	return form;
}

/** The end of a day of the calendar, local time; null for text that is not a date. */
export function endOfDay(date: string): Date | null {
	const match = /^(\d{4})-(\d{2})-(\d{2})$/.exec(date);
	if (!match) return null;
	const [year, month, day] = [Number(match[1]), Number(match[2]), Number(match[3])];
	const at = new Date(year, month - 1, day, 23, 59, 0, 0);
	// 2026-02-31 rolls over to March: not a date.
	if (at.getMonth() !== month - 1 || at.getDate() !== day) return null;
	return at;
}

/** The moment the link ends: null never, undefined for a date that is not valid. */
export function expiryOf(form: LinkForm, now: Date): Date | null | undefined {
	switch (form.expiry) {
		case 'never':
			return null;
		case 'date':
			return endOfDay(form.date) ?? undefined;
		default:
			return new Date(now.getTime() + { '1d': 1, '7d': 7, '30d': 30 }[form.expiry] * DAY_MS);
	}
}

/** A whole number from a field, or null when it is not one. */
function whole(text: string): number | null {
	const trimmed = text.trim();
	return /^\d{1,10}$/.test(trimmed) ? Number(trimmed) : null;
}

/** A size in MiB, decimals allowed ("0,5"), as bytes; null when it is not a number. */
export function bytesOf(text: string): number | null {
	const trimmed = text.trim().replace(',', '.');
	if (!/^\d{1,9}(\.\d{1,3})?$/.test(trimmed)) return null;
	return Math.round(Number(trimmed) * MIB);
}

/** What the browser can refuse before asking the server, with the server's field names. */
export function validateForm(
	form: LinkForm,
	now: Date,
	options: { editing?: boolean; hadPassword?: boolean } = {}
): FieldErrors {
	const errors: FieldErrors = {};
	if (form.expiry === 'date') {
		const at = endOfDay(form.date);
		if (form.date.trim() === '') errors.expiresAt = 'required';
		else if (!at || at.getTime() <= now.getTime()) errors.expiresAt = 'invalid';
		else if (at.getTime() > now.getTime() + EXPIRY_MAX_MS) errors.expiresAt = 'too_long';
	}
	const keeps = options.editing && options.hadPassword && form.password === '';
	if (form.passwordOn && !keeps) {
		// The links' rule, as the server checks it; an empty field is its
		// "required".
		const code = form.password === '' ? 'required' : checkPassword(linkRule(), form.password);
		if (code) errors.password = code;
	}
	const count = (field: string, on: boolean, text: string) => {
		if (!on) return;
		const n = whole(text);
		if (n === null || n < 1 || n > COUNT_MAX) errors[field] = 'invalid';
	};
	if (form.kind === 'share') count('maxDownloads', form.limitDownloads, form.downloads);
	else {
		count('maxFiles', form.limitFiles, form.files);
		if (form.limitSize) {
			const bytes = bytesOf(form.sizeMib);
			if (bytes === null || bytes < 1 || bytes > BYTES_MAX) errors.maxFileBytes = 'invalid';
		}
	}
	return errors;
}

/** The limits of the form, as the request names them: null removes a limit. */
function limits(form: LinkForm) {
	const share = form.kind === 'share';
	return {
		maxDownloads: share && form.limitDownloads ? whole(form.downloads) : null,
		maxFiles: !share && form.limitFiles ? whole(form.files) : null,
		maxFileBytes: !share && form.limitSize ? bytesOf(form.sizeMib) : null
	};
}

/** POST /links. The form must have passed `validateForm`. */
export function createRequest(form: LinkForm, nodeId: string, now: Date): CreateLinkRequest {
	const end = expiryOf(form, now);
	return {
		kind: form.kind,
		nodeId,
		expiresAt: end === undefined ? undefined : end === null ? null : end.toISOString(),
		password: form.passwordOn ? form.password : null,
		...limits(form)
	};
}

/**
 * PATCH /links/{id}: only what changed. A password field left empty on a link
 * that has one keeps it; unchecking the box removes it.
 */
export function updateRequest(form: LinkForm, link: ShareLink, now: Date): UpdateLinkRequest {
	const request: UpdateLinkRequest = {};
	const end = expiryOf(form, now);
	const before = link.expiresAt === null ? null : new Date(link.expiresAt);
	// A date left as it was is not sent again: the link keeps its exact moment.
	const same =
		end === undefined ||
		(end === null && before === null) ||
		(end !== null &&
			before !== null &&
			form.expiry === 'date' &&
			localDate(before) === form.date);
	if (!same) request.expiresAt = end === null || end === undefined ? null : end.toISOString();
	if (!form.passwordOn) {
		if (link.hasPassword) request.password = null;
	} else if (form.password !== '') request.password = form.password;
	const wanted = limits(form);
	if (link.kind === 'share') {
		if (wanted.maxDownloads !== link.maxDownloads) request.maxDownloads = wanted.maxDownloads;
	} else {
		if (wanted.maxFiles !== link.maxFiles) request.maxFiles = wanted.maxFiles;
		if (wanted.maxFileBytes !== link.maxFileBytes) request.maxFileBytes = wanted.maxFileBytes;
	}
	return request;
}

/** True when the request would change nothing. */
export const isEmptyUpdate = (request: UpdateLinkRequest): boolean =>
	Object.keys(request).length === 0;
