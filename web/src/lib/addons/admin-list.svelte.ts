import { toast } from 'svelte-sonner';
import { goto } from '$app/navigation';
import { resolve } from '$app/paths';
import { api, ApiError, type AdminAddon, type AdminAddonsResponse } from '#lib/api/index.ts';
import { session } from '#lib/auth/session.svelte.ts';
import { pending } from '#lib/forms/pending.svelte.ts';
import * as m from '#lib/paraglide/messages.js';
import { shouldPollTools, TOOLS_POLL_MS } from './model.ts';

/** What a page of Administration > Components tells the list about itself. */
export interface AddonsListOptions {
	/** The page holds changes not saved: an expired session says they are lost. */
	lost: () => boolean;
}

/*
 * The list of GET /admin/addons as a page of Administration > Components
 * reads it: loaded once the page is mounted, read again after a save that
 * did not go through, and read again a bounded number of times while the
 * server is still checking the Tools service (#344). An expired session
 * (401) leads to the sign-in page, once. Built during a component's
 * initialisation: its effects live as long as that component.
 */
export class AddonsList {
	status = $state<'loading' | 'ready' | 'error'>('loading');
	list = $state<AdminAddonsResponse | null>(null);
	/** The reads are used up and the check still did not answer: the cards say to reload. */
	stalled = $state(false);
	/** What the page announces to a screen reader about the check, "" before any. */
	toolsAnnouncement = $state('');

	readonly addons = $derived<AdminAddon[]>(this.list?.addons ?? []);

	#lost: () => boolean;
	#polls = 0;
	#wasChecking = false;
	/** The last answer the page showed (`toolsAvailable`), null before any. */
	#known: boolean | null = null;
	/** The session is gone: set once, so the calls still in flight say it only once. */
	#gone = false;

	constructor(options: AddonsListOptions) {
		this.#lost = options.lost;

		$effect(() => {
			const list = this.list;
			if (!list) return;
			// "Checking..." only before the first answer (#160): during a later
			// check the page shows the last answer, and says nothing.
			if (list.toolsChecking && !list.toolsAnswered) {
				this.#wasChecking = true;
				this.toolsAnnouncement = m.addons_tools_status_checking();
				return;
			}
			// The answer is said when it changes, or after "Checking...": never
			// at the end of each check that finds the same.
			const available = list.toolsAvailable;
			if (this.#wasChecking || (this.#known !== null && this.#known !== available)) {
				this.toolsAnnouncement = available
					? m.addons_tools_status_ready()
					: m.addons_tools_status_down();
			}
			this.#wasChecking = false;
			this.#known = available;
		});

		$effect(() => {
			if (!shouldPollTools(this.list, this.#polls)) {
				this.stalled = this.list?.toolsChecking === true && !this.list.toolsAnswered;
				return;
			}
			const timer = setTimeout(() => void this.#poll(), TOOLS_POLL_MS);
			return () => clearTimeout(timer);
		});

		$effect(() => {
			void this.load();
		});
	}

	/** The session expired: said once. */
	get gone(): boolean {
		return this.#gone;
	}

	async expired() {
		if (this.#gone) return;
		this.#gone = true;
		const lost = this.#lost();
		pending.abandon();
		session.expire();
		if (lost) toast.error(m.admin_session_expired());
		await goto(resolve('/login'));
	}

	/** A save or a read starts: the polls start again from zero. */
	resetPolls() {
		this.#polls = 0;
		this.stalled = false;
	}

	async #poll() {
		this.#polls++;
		const seen = this.list;
		try {
			const next = await api.adminAddons();
			// A save or a reread answered meanwhile: its list is newer.
			if (this.list === seen) this.list = next;
		} catch (error) {
			if (error instanceof ApiError && error.status === 401) await this.expired();
			// Any other failure keeps the last state, and says to reload.
			else if (this.list === seen) this.stalled = true;
		}
	}

	async load() {
		this.status = 'loading';
		this.resetPolls();
		try {
			this.list = await api.adminAddons();
			this.status = 'ready';
		} catch (error) {
			if (error instanceof ApiError && error.status === 401) await this.expired();
			else this.status = 'error';
		}
	}

	/** Reads the list again; null when the read failed (a 401 has led to the sign-in page). */
	async reread(): Promise<AdminAddonsResponse | null> {
		this.resetPolls();
		try {
			this.list = await api.adminAddons();
			return this.list;
		} catch (error) {
			if (error instanceof ApiError && error.status === 401) await this.expired();
			return null;
		}
	}
}
