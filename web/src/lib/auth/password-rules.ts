import { api } from '#lib/api/index.ts';
import { setPasswordRules } from './rules.ts';

/*
 * Reads the password rules the server holds (GET /auth/password-rules, no
 * session needed) once, for the checks of the browser (rules.ts): the Users
 * page, the Account page and the Share dialog call it when they open. Until
 * it answers, and if it fails, the defaults of 0.5.0 stay: the server checks
 * again either way.
 */
let loading: Promise<void> | null = null;

export function loadPasswordRules(): Promise<void> {
	loading ??= api.teams.passwords
		.rules()
		.then(setPasswordRules)
		.catch(() => {
			loading = null;
		});
	return loading;
}
