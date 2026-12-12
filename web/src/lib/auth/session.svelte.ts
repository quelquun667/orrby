import { clearBadges } from '#lib/addons/badges.svelte.ts';
import { reopenPasswordNotice } from '#lib/auth/password-notice.ts';
import {
	api,
	ApiError,
	onAddonNotFound,
	onOriginRefused,
	onPasswordChangeRequired,
	type AddedAddon,
	type LoginChallenge,
	type LoginCodeRequest,
	type LoginRequest,
	type MeUpdate,
	type User
} from '#lib/api/index.ts';

/**
 * The state the guard and the shell share: is setup done, and who is signed
 * in. It is read once by the root load, then kept up to date by the screens
 * that change it (setup, login, logout).
 */
class Session {
	setupDone = $state<boolean>(false);
	user = $state<User | null>(null);
	/** The components the admin added (GET /auth/me), for the menus, screens and actions. */
	addons = $state.raw<AddedAddon[]>([]);
	/** v0.5: the person may create share and drop links (GET /auth/me `canCreateLinks`). */
	canCreateLinks = $state(false);
	/** 1.3: exports are on (GET /auth/me `canExport`); the "Export" buttons hide when false. */
	canExport = $state(false);
	/** 1.8: Orrby's address in effect (GET /auth/me `baseUrl`), "" without one; the banner and the CalDAV and WebDAV addresses read it. */
	baseUrl = $state('');
	/** 1.2: a newer release is out (GET /auth/me `update`, administrators only), else null. */
	update = $state.raw<MeUpdate | null>(null);
	#loading: Promise<void> | null = null;
	/**
	 * Which read of the session is the last one asked for. Reads can overlap
	 * (two saves in a row, a forced load while a refresh runs) and their
	 * answers can arrive in any order: only the last one asked for may apply.
	 */
	#generation = 0;
	/** The last read asked for, to wait for when a read finds it has been replaced. */
	#latest: Promise<unknown> = Promise.resolve();

	/** Asks the server once; later calls reuse the answer unless `force`. */
	load(force = false): Promise<void> {
		if (force || !this.#loading) {
			const read = this.#fetch();
			this.#latest = read;
			this.#loading = read;
		}
		return this.#loading;
	}

	async #fetch(): Promise<void> {
		const mine = ++this.#generation;
		try {
			const done = (await api.setupStatus()).done;
			if (mine !== this.#generation) return void (await this.#latest);
			this.setupDone = done;
			this.user = null;
			this.addons = [];
			this.canCreateLinks = false;
			this.canExport = false;
			this.baseUrl = '';
			this.update = null;
			if (done) {
				try {
					const me = await api.me();
					if (mine !== this.#generation) return void (await this.#latest);
					this.user = me.user;
					this.addons = me.addons ?? [];
					this.canCreateLinks = me.canCreateLinks === true;
					this.canExport = me.canExport === true;
					this.baseUrl = me.baseUrl ?? '';
					this.update = me.update ?? null;
				} catch (error) {
					if (mine !== this.#generation) return void (await this.#latest);
					if (!(error instanceof ApiError) || error.status !== 401) throw error;
				}
			}
		} catch (error) {
			if (mine === this.#generation) this.#loading = null; // let the next navigation try again
			throw error;
		}
	}

	/** The reads in flight are outdated: none applies, and none waits for another. */
	#cancelReads(): void {
		this.#generation++;
		this.#latest = Promise.resolve();
	}

	/**
	 * Signs in with the password. An account with two-step sign-in answers a
	 * token for `loginCode` instead of the user: nobody is signed in yet.
	 */
	async login(request: LoginRequest): Promise<User | LoginChallenge['twoFactor']> {
		const answer = await api.login(request);
		if ('twoFactor' in answer) return answer.twoFactor;
		this.user = answer.user;
		reopenPasswordNotice();
		this.canCreateLinks = answer.user.linkPermission?.effective === true;
		await this.#readMeAfterSignIn();
		return answer.user;
	}

	/** The code step of two-step sign-in. */
	async loginCode(request: LoginCodeRequest): Promise<User> {
		const { user } = await api.loginCode(request);
		this.user = user;
		reopenPasswordNotice();
		this.canCreateLinks = user.linkPermission?.effective === true;
		await this.#readMeAfterSignIn();
		return user;
	}

	/**
	 * The page was loaded signed out, so its `addons`, `canExport` and `update`
	 * are empty: reads GET /auth/me once, before the caller leaves the sign-in
	 * page, so the menu shows the components from its first display. A
	 * failure keeps the empty lists: the next read of the menu fills them.
	 */
	async #readMeAfterSignIn(): Promise<void> {
		await this.refreshAddons();
	}

	/**
	 * Reads the added components again (the admin just changed them, or a
	 * screen of a component is about to open). A failure keeps what is known.
	 * Returns false when the session is gone (401): the caller sends to the
	 * sign-in page rather than showing a page as if nothing were added.
	 */
	async refreshAddons(): Promise<boolean> {
		const read = this.#readAddons();
		this.#latest = read;
		return read;
	}

	/** The shared read of the menu, while one is in flight. */
	#sharedRead: Promise<boolean | null> | null = null;
	/** When the last shared read started (ms). */
	#sharedAt = -Infinity;

	/**
	 * `refreshAddons` for the signals that come in bursts (a 404 `addon_not_found`
	 * on several calls, the tab coming back to the front): the calls that cross
	 * share the read in flight, and a read that started less than `minGapMs`
	 * ago is not made again (#78). Returns what `refreshAddons` returns, or null
	 * when nothing was read (the last read is recent enough).
	 */
	refreshAddonsShared(minGapMs: number): Promise<boolean | null> {
		if (this.#sharedRead) return this.#sharedRead;
		if (Date.now() - this.#sharedAt < minGapMs) return Promise.resolve(null);
		this.#sharedAt = Date.now();
		const read = this.refreshAddons().finally(() => {
			this.#sharedRead = null;
		});
		this.#sharedRead = read;
		return read;
	}

	/**
	 * How long until `refreshAddonsShared(minGapMs)` reads again (0 when it would
	 * read now). A signal that `refreshAddonsShared` answered null for is not
	 * lost: the caller asks again once this time has passed.
	 */
	addonsReadWaitMs(minGapMs: number): number {
		return Math.max(0, minGapMs - (Date.now() - this.#sharedAt));
	}

	async #readAddons(): Promise<boolean> {
		const mine = ++this.#generation;
		try {
			const me = await api.me();
			// A newer read was asked for meanwhile: its answer is the one that counts.
			if (mine !== this.#generation) return this.#superseded();
			this.addons = me.addons ?? [];
			this.canCreateLinks = me.canCreateLinks === true;
			this.canExport = me.canExport === true;
			this.baseUrl = me.baseUrl ?? '';
			this.update = me.update ?? null;
		} catch (error) {
			if (mine !== this.#generation) return this.#superseded();
			if (error instanceof ApiError && error.status === 401) {
				this.expire();
				return false;
			}
		}
		return true;
	}

	async #superseded(): Promise<boolean> {
		await this.#latest.catch(() => undefined);
		return this.user !== null;
	}

	async logout(): Promise<void> {
		this.#cancelReads(); // a read still in flight must not bring the session back
		try {
			await api.logout();
		} finally {
			this.user = null;
			this.addons = [];
			this.canCreateLinks = false;
			this.canExport = false;
			this.baseUrl = '';
			this.update = null;
			clearBadges();
		}
	}

	/** After POST /setup: setup is done and the new admin is signed in. */
	completeSetup(user: User): void {
		this.setupDone = true;
		this.user = user;
		this.canCreateLinks = true; // the first account is an administrator
	}

	/** A 401 from any call: the session is gone. */
	expire(): void {
		this.#cancelReads();
		this.user = null;
		this.addons = [];
		this.canCreateLinks = false;
		this.canExport = false;
		this.baseUrl = '';
		this.update = null;
		clearBadges();
	}
}

export const session = new Session();

// A 404 `addon_not_found` from a component's route (removed, or closed to this
// account, #78): the menu is read again, at most once every 5 s, once for a burst.
export const ADDON_GONE_GAP_MS = 5000;
onAddonNotFound(() => void session.refreshAddonsShared(ADDON_GONE_GAP_MS));

// A change refused as coming from another address than Orrby's (403 `forbidden`, reason `cross_origin`): the address
// may have been changed from another tab, so read it again (at most every 5 s) for the banner of the app.
onOriginRefused(() => void session.refreshAddonsShared(ADDON_GONE_GAP_MS));

// A 403 `password_change_required` from any call: the layout leads to Account.
onPasswordChangeRequired(() => {
	if (session.user) session.user = { ...session.user, mustChangePassword: true };
});
