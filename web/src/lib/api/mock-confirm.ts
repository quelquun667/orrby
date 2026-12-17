import { ApiError, retryAfterConfirm } from './client.ts';
import type { Api, ConfirmReturn } from './types.ts';

/*
 * The confirmed mode in the mock (#329), for `npm run dev:mock`, the tests
 * and the captures: `?demo-confirm=password`, `code` or `sso` makes the
 * sensitive actions (accounts, tokens, component settings, erasing a
 * component's data, S3 keys, the vault) answer 403 `confirm_required` until the session is confirmed, as
 * the server does after 10 minutes. The password "wrong" and the code
 * "wrong" are refused. With `sso`, the "provider" is the page itself: the
 * browser comes back with `?confirm=ok`, and a `?confirm=<other value>` in
 * the address shows the failure the same way (the demo then stays unconfirmed).
 */

export type ConfirmDemo = 'password' | 'code' | 'sso';

const WINDOW_MS = 10 * 60 * 1000;

/** The answer of the demo's "provider" for a start: back to `return`, with the outcome added. */
export function ssoReturnUrl(back: string, outcome: ConfirmReturn): string {
	return `${back}${back.includes('?') ? '&' : '?'}confirm=${outcome}`;
}

export function withConfirmDemo(
	api: Api,
	mode: ConfirmDemo,
	now: () => number,
	/** The address the page was opened with: a `confirm=ok` in it is a confirmation done at the provider. */
	search: string
): Api {
	let confirmedAt: number | null =
		new URLSearchParams(search).get('confirm') === 'ok' ? now() : null;
	const how = {
		method: mode === 'sso' ? ('sso' as const) : ('password' as const),
		needsCode: mode === 'code'
	};

	function check(): void {
		if (confirmedAt !== null && now() - confirmedAt <= WINDOW_MS) return;
		throw new ApiError(403, 'confirm_required', 'Confirm your identity first', {
			confirm: how
		});
	}

	function guarded<A extends unknown[], R>(call: (...args: A) => Promise<R>) {
		return (...args: A): Promise<R> =>
			retryAfterConfirm(async () => {
				check();
				return call(...args);
			});
	}

	return {
		...api,
		createUser: guarded(api.createUser),
		updateUser: guarded(api.updateUser),
		deleteUser: guarded(api.deleteUser),
		saveAddonSettings: guarded(api.saveAddonSettings),
		// 1.8: Orrby's address changes the origin the server accepts.
		setBaseUrl: guarded(api.setBaseUrl),
		// 1.4: the server backup asks a confirmation for what it writes and downloads.
		serverBackup: {
			...api.serverBackup,
			saveSchedule: guarded(api.serverBackup.saveSchedule),
			run: guarded(api.serverBackup.run),
			saveOffsite: guarded(api.serverBackup.saveOffsite),
			runOffsite: guarded(api.serverBackup.runOffsite),
			confirmDownload: guarded(api.serverBackup.confirmDownload),
			confirmArchive: guarded(api.serverBackup.confirmArchive)
		},
		// An erase of a component's data only: a plan that adds or keeps the data goes on.
		applyAddons: (request) =>
			request.changes.some((c) => c.data === 'erase')
				? guarded(api.applyAddons)(request)
				: api.applyAddons(request),
		saveS3Keys: guarded(api.saveS3Keys),
		resetVault: guarded(api.resetVault),
		// 1.12.0: the recovery key, and turning the encryption of the files on or off.
		filesCryptKey: guarded(api.filesCryptKey),
		filesCryptStart: guarded(api.filesCryptStart),
		filesCryptDisable: guarded(api.filesCryptDisable),
		filesCryptApprove: guarded(api.filesCryptApprove),
		teams: {
			...api.teams,
			tokens: { ...api.teams.tokens, create: guarded(api.teams.tokens.create) }
		},
		directory: {
			...api.directory,
			decideConflict: guarded(api.directory.decideConflict),
			applyHeld: guarded(api.directory.applyHeld)
		},
		async confirm({ password, code }) {
			await new Promise((resolve) => setTimeout(resolve, 150));
			if (how.method === 'sso')
				throw new ApiError(403, 'confirm_by_sso', 'Confirm at the provider');
			if (password === 'wrong') throw new ApiError(403, 'wrong_password', 'Wrong password');
			if (how.needsCode && code === 'wrong')
				throw new ApiError(403, 'invalid_code', 'Wrong code');
			confirmedAt = now();
		},
		async confirmSso({ return: back }) {
			await new Promise((resolve) => setTimeout(resolve, 150));
			if (how.method !== 'sso')
				throw new ApiError(403, 'confirm_by_password', 'Confirm with the password');
			return { url: ssoReturnUrl(back, 'ok') };
		},
		async me() {
			const me = await api.me();
			const until =
				confirmedAt === null ? null : new Date(confirmedAt + WINDOW_MS).toISOString();
			return { ...me, confirm: { ...how, until } };
		}
	};
}
