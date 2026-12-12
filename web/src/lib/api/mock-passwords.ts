import type { FieldCode, PasswordRule } from './types.ts';
import { checkAccountPassword } from '#lib/auth/rules.ts';

/*
 * The account password rule of the mock server (`npm run dev:mock`), as the
 * real one (auth.CheckAccountPassword): the browser's rule, then `common`.
 * The server's list holds 48,540 passwords (internal/auth/common-passwords.txt);
 * the mock knows a few of them, enough to try the refusal.
 */
export const MOCK_COMMON_PASSWORDS: ReadonlySet<string> = new Set([
	'1234567890',
	'azertyuiop',
	'motdepasse',
	'password123',
	'qwertyuiop',
	'soleil123'
]);

export function mockAccountPassword(
	rule: PasswordRule,
	password: string,
	username: string
): FieldCode | null {
	const code = checkAccountPassword(rule, password, username);
	if (code) return code;
	return MOCK_COMMON_PASSWORDS.has(password.toLowerCase()) ? 'common' : null;
}
