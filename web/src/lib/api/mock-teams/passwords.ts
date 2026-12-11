import { ApiError } from '../client.ts';
import type { AdminPasswordRules, FieldErrors, PasswordRule, PasswordRules } from '../types.ts';
import {
	DEFAULT_ACCOUNT_RULE,
	DEFAULT_LINK_RULE,
	RULE_MIN_KINDS_HIGH,
	RULE_MIN_LENGTH_HIGH,
	RULE_MIN_LENGTH_LOW,
	ruleFromDirectory
} from '#lib/auth/rules.ts';
import type { PasswordsApi } from '../teams/passwords.ts';
import { mockAccountPassword } from '../mock-passwords.ts';
import type { MockTeamsContext } from './context.ts';

/*
 * The mock of api.teams.passwords (#275), for `npm run dev:mock` and the tests:
 * the same rules as the contract (types.ts, "Teams: password rules and one's own password"), kept in memory.
 * This file belongs to #275 alone. The mock keeps no password: the current
 * password MOCK_WRONG_PASSWORD is the wrong one, any other is right.
 */
export const MOCK_WRONG_PASSWORD = 'wrong-password';

function validation(fields: FieldErrors): ApiError {
	return new ApiError(422, 'validation', 'Some fields are invalid', { fields });
}

const KEYS = ['upper', 'lower', 'digit', 'special'] as const;

function checkRule(name: string, rule: PasswordRule | undefined, fields: FieldErrors): void {
	if (rule === undefined) return;
	for (const key of KEYS)
		if (typeof rule[key] !== 'boolean') fields[`${name}.${key}`] = 'required';
	if (typeof rule.minLength !== 'number') fields[`${name}.minLength`] = 'required';
	else if (rule.minLength < RULE_MIN_LENGTH_LOW || rule.minLength > RULE_MIN_LENGTH_HIGH)
		fields[`${name}.minLength`] = 'invalid';
	if (
		rule.minKinds !== undefined &&
		(!Number.isInteger(rule.minKinds) ||
			rule.minKinds < 0 ||
			rule.minKinds > RULE_MIN_KINDS_HIGH)
	)
		fields[`${name}.minKinds`] = 'invalid';
}

export function mockPasswords(context: MockTeamsContext): PasswordsApi {
	let rules: PasswordRules = {
		accounts: { ...DEFAULT_ACCOUNT_RULE },
		links: { ...DEFAULT_LINK_RULE },
		flagOutsideRule: true
	};
	// The mock has a directory component added, and has read this rule.
	let followDirectory = false;
	const directory = { minLength: 12, complex: true, readAt: '2026-11-26T08:30:00Z' };
	const copy = (): PasswordRules => structuredClone(rules);
	const adminCopy = (): AdminPasswordRules => ({
		...copy(),
		followDirectory,
		directory: { ...directory },
		directoryAvailable: true
	});
	const admin = () => {
		if (!context.admin().isAdmin) throw new ApiError(403, 'forbidden', 'Administrators only');
	};
	return {
		async rules() {
			await context.delay();
			return copy();
		},
		async adminRules() {
			await context.delay();
			admin();
			return adminCopy();
		},
		async saveRules(patch) {
			await context.delay();
			admin();
			const fields: FieldErrors = {};
			checkRule('accounts', patch.accounts, fields);
			checkRule('links', patch.links, fields);
			if (Object.keys(fields).length > 0) throw validation(fields);
			const { followDirectory: follow, ...sent } = structuredClone(patch);
			rules = { ...rules, ...sent };
			if (follow !== undefined) followDirectory = follow;
			// Following, the accounts' rule is the directory's.
			if (followDirectory)
				rules.accounts = ruleFromDirectory(directory.minLength, directory.complex);
			return adminCopy();
		},
		async changeOwnPassword(request) {
			await context.delay();
			context.signedIn();
			const code = mockAccountPassword(
				rules.accounts,
				request.newPassword,
				context.signedIn().username
			);
			if (code) throw validation({ newPassword: code });
			if (request.currentPassword === '' || request.currentPassword === MOCK_WRONG_PASSWORD)
				throw new ApiError(403, 'wrong_password', 'This password is not right');
		}
	};
}
