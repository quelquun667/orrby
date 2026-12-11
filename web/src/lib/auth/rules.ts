/*
 * Account rules shared with the backend (internal/auth must implement the
 * same ones). Pure functions: the UI validates live with them, and the
 * server answers 422 with the same field codes when a client skips them.
 *
 * Check order, so both sides report the same code for the same input:
 * required, then too_short, then too_long, then invalid.
 */
import type { FieldCode, PasswordRule, PasswordRules } from '#lib/api/types.ts';

export const USERNAME_MIN = 3;
export const USERNAME_MAX = 32;
export const PASSWORD_MIN = 10;
export const PASSWORD_MAX = 256;

/** Lowercase letters, digits, ".", "_" and "-", starting with a letter. */
const USERNAME_PATTERN = /^[a-z][a-z0-9._-]*$/;

/** Length in characters (Unicode code points), not UTF-16 units or bytes. */
function length(value: string): number {
	return [...value].length;
}

/** The first rule a username breaks, or null when it is acceptable. */
export function validateUsername(username: string): FieldCode | null {
	if (username === '') return 'required';
	if (length(username) < USERNAME_MIN) return 'too_short';
	if (length(username) > USERNAME_MAX) return 'too_long';
	if (!USERNAME_PATTERN.test(username)) return 'invalid';
	return null;
}

/** The rules of 0.5.0, which a server without settings keeps (types.ts, "password rules"). */
export const DEFAULT_ACCOUNT_RULE: PasswordRule = {
	minLength: PASSWORD_MIN,
	minKinds: 0,
	upper: false,
	lower: false,
	digit: false,
	special: false
};
export const DEFAULT_LINK_RULE: PasswordRule = {
	minLength: 8,
	minKinds: 0,
	upper: true,
	lower: true,
	digit: true,
	special: true
};
/** Bounds of a rule's minimum length (both rules). */
export const RULE_MIN_LENGTH_LOW = 8;
export const RULE_MIN_LENGTH_HIGH = 128;
/** Most kinds a rule may ask for: all four. */
export const RULE_MIN_KINDS_HIGH = 4;

/** A kind of character a password rule may ask for. */
export type PasswordKind = 'upper' | 'lower' | 'digit' | 'special';

/**
 * The classes of auth.CheckPassword on the server: an upper-case letter (Lu),
 * a lower-case letter (Ll), a decimal digit (Nd), and a special character,
 * anything neither a letter nor a number (a space counts). The same on every
 * code point: rules.test.ts and internal/auth hold the same fingerprint.
 */
export const PASSWORD_KINDS: readonly [PasswordKind, RegExp][] = [
	['upper', /\p{Lu}/u],
	['lower', /\p{Ll}/u],
	['digit', /\p{Nd}/u],
	['special', /[^\p{L}\p{N}]/u]
];

/**
 * The accounts' rule a directory's rule maps to (auth.RuleFromDirectory): the
 * domain's minimum length bounded to 8 to 128, three kinds out of four when
 * the domain asks for complexity (DOMAIN_PASSWORD_COMPLEX), none otherwise,
 * no kind required by name.
 */
export function ruleFromDirectory(minLength: number, complex: boolean): PasswordRule {
	return {
		minLength: Math.min(Math.max(minLength, RULE_MIN_LENGTH_LOW), RULE_MIN_LENGTH_HIGH),
		minKinds: complex ? 3 : 0,
		upper: false,
		lower: false,
		digit: false,
		special: false
	};
}

/** The kinds `rule` asks for and `password` lacks, in the order of the rule (all four by default). */
export function missingKinds(
	password: string,
	rule: PasswordRule = DEFAULT_LINK_RULE
): PasswordKind[] {
	return PASSWORD_KINDS.filter(([name, kind]) => rule[name] && !kind.test(password)).map(
		([name]) => name
	);
}

/** How many of the four kinds `password` holds (auth.KindCount). */
export function kindCount(password: string): number {
	return PASSWORD_KINDS.filter(([, kind]) => kind.test(password)).length;
}

/**
 * The one password rule of accounts and links, as auth.CheckPassword: the
 * first code in the order required, too_short, too_long, weak (a kind the
 * rule asks for is missing, or fewer than `minKinds` kinds), or null when
 * the password follows it.
 */
export function checkPassword(rule: PasswordRule, password: string): FieldCode | null {
	if (password === '') return 'required';
	if (length(password) < rule.minLength) return 'too_short';
	if (length(password) > PASSWORD_MAX) return 'too_long';
	if (missingKinds(password, rule).length > 0 || kindCount(password) < rule.minKinds)
		return 'weak';
	return null;
}

/*
 * The rules the server holds, read once by loadPasswordRules
 * (#lib/auth/password-rules.ts); the defaults until then, and for the setup
 * (a new server has no settings).
 */
let current: PasswordRules = {
	accounts: DEFAULT_ACCOUNT_RULE,
	links: DEFAULT_LINK_RULE,
	flagOutsideRule: true
};

export function setPasswordRules(rules: PasswordRules): void {
	current = rules;
}

/** The accounts' rule the server holds (the default until it is read). */
export function accountRule(): PasswordRule {
	return current.accounts;
}

/** The links' rule the server holds (the default until it is read). */
export function linkRule(): PasswordRule {
	return current.links;
}

/** Unicode format characters (category Cf: U+200B, U+200C, U+200D, U+2060, U+FEFF...). */
const FORMAT_CHARACTERS = /\p{Cf}/gu;
/** The spaces Go's unicode.IsSpace knows (\s plus U+0085), at either edge. */
const EDGE_SPACES = /^[\s\u0085]+|[\s\u0085]+$/g;

/**
 * A password as a person sees it: without its format characters (they show
 * nothing) and without the spaces at its edges, as auth.visibleOf on the
 * server. The three refusals of an account password look at this; the
 * password saved is the one typed.
 */
export function visibleOf(password: string): string {
	return password.replace(FORMAT_CHARACTERS, '').replace(EDGE_SPACES, '');
}

/** The least number of different characters of an account password (auth.MinDistinct). */
export const MIN_DISTINCT = 5;

/**
 * The rule of an account's password in the browser, as
 * auth.CheckAccountPassword: the code of checkPassword first, then
 * `has_username` (the username, trimmed and in lower case, is at least
 * USERNAME_MIN characters long and lies in the password in lower case), then
 * `repetitive` (fewer than MIN_DISTINCT different characters, in lower
 * case), the three on the password as a person sees it (visibleOf: no edge
 * spaces, no format characters). The third refusal, `common` (one of the most used passwords), is
 * the server's alone: its list stays out of the browser.
 */
export function checkAccountPassword(
	rule: PasswordRule,
	password: string,
	username: string
): FieldCode | null {
	const code = checkPassword(rule, password);
	if (code) return code;
	const lower = visibleOf(password).toLowerCase();
	const name = username.trim().toLowerCase();
	if (length(name) >= USERNAME_MIN && lower.includes(name)) return 'has_username';
	// By code points, as the server: [...lower], not the UTF-16 units of `lower`.
	if (new Set([...lower]).size < MIN_DISTINCT) return 'repetitive';
	return null;
}

/**
 * The first rule a new account password breaks for `username`, or null when
 * the browser accepts it (the server may still answer `common`).
 */
export function validateAccountPassword(
	password: string,
	username: string,
	rule: PasswordRule = accountRule()
): FieldCode | null {
	return checkAccountPassword(rule, password, username);
}

/** The first rule an account password breaks, or null when it is acceptable. */
export function validatePassword(
	password: string,
	rule: PasswordRule = accountRule()
): FieldCode | null {
	return checkPassword(rule, password);
}

export type StrengthLevel = 'weak' | 'fair' | 'strong';

export interface Strength {
	level: StrengthLevel;
	/** 0 to 7: length points (0 to 4) plus variety points (0 to 3). */
	score: number;
}

/**
 * An advisory estimate of how hard a password is to guess, from its length
 * and its character variety, lowered when it repeats the username. It never
 * blocks anything: validatePassword is the only gate.
 */
export function passwordStrength(password: string, username = ''): Strength {
	const size = length(password);
	if (size === 0) return { level: 'weak', score: 0 };

	let score = size < 10 ? 0 : size < 12 ? 1 : size < 16 ? 2 : size < 20 ? 3 : 4;
	const classes = [/[a-z]/, /[A-Z]/, /[0-9]/, /[^a-zA-Z0-9]/].filter((re) => re.test(password));
	score += Math.max(0, classes.length - 1);

	const name = username.trim().toLowerCase();
	if (name.length >= USERNAME_MIN && password.toLowerCase().includes(name)) score -= 3;
	// "aaaaaaaaaaaa" is long, but it is not a strong password.
	if (new Set(password).size < 5) score = Math.min(score, 1);

	score = Math.max(0, Math.min(7, score));
	return { level: score <= 2 ? 'weak' : score <= 4 ? 'fair' : 'strong', score };
}

/** Characters of a setup code, dashes excluded: "XXXX-XXXX-XXXX" (internal/auth/setupcode.go). */
export const SETUP_CODE_LENGTH = 12;

/**
 * A typed setup code as the server compares it: upper case, without spaces
 * or dashes, so "k7qm 4xj2 pr8t" matches "K7QM-4XJ2-PR8T". The wizard sends this form.
 */
export function normalizeSetupCode(typed: string): string {
	// Like Go's unicode.IsSpace plus "-", the dashes U+2010 to U+2015 and the
	// minus sign U+2212 (internal/auth/setupcode.go).
	return typed.toUpperCase().replace(/[\s\u0085\u2010-\u2015\u2212-]/g, '');
}

/**
 * `required` for nothing typed, `invalid` for anything but 12 letters and
 * digits once normalized. Whether it is the right code, only the server
 * knows.
 */
export function validateSetupCode(typed: string): FieldCode | null {
	const code = normalizeSetupCode(typed);
	if (code === '') return 'required';
	return new RegExp(`^[A-Z0-9]{${SETUP_CODE_LENGTH}}$`).test(code) ? null : 'invalid';
}
