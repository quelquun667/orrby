<script lang="ts">
	import { beforeNavigate, goto } from '$app/navigation';
	import Deferred from '#lib/components/app/Deferred.svelte';
	import { session } from '#lib/auth/session.svelte.ts';
	import * as m from '#lib/paraglide/messages.js';
	import {
		afterWait,
		goOnTo,
		heldBack,
		leaveDecision,
		shouldWarnOnUnload,
		type HeldBack
	} from './guard.ts';
	import { pending } from './pending.svelte.ts';

	/*
	 * Mounted once, in the app shell, so every way out of a screen with pending
	 * changes goes through it: the tabs, the sidebar, the browser's back button.
	 * A navigation is cancelled and a three button dialog asks; the person
	 * then goes on to the original target, or stays. Signing out asks the same
	 * way (`pending.askBeforeLeaving`), before the session ends. Closing or reloading the
	 * tab is the browser's own warning (`beforeunload`), only while something
	 * is pending. Focus starts on "Stay", the choice that loses nothing.
	 * The window itself (LeaveDialog) is fetched once the page is drawn, like the
	 * other dialogs (see Deferred), and at once when a navigation is held back
	 * before it is there; the guard stays here because it has to be in place from
	 * the first navigation. A back button goes on by the same step in the history
	 * (see goOnTo), as the sharing window does.
	 *
	 * While a save runs (#156) a way out is held back the same way, but the
	 * window only says "Saving" and offers "Stay": the save may be sending what
	 * the person is about to leave, and "Save and leave" has nothing to start.
	 * When the save ends, the way out goes on by itself if nothing is left
	 * pending; a refusal keeps the person on the page, with the message shown
	 * there; an expired session drops the held way out, the sign-in screen wins.
	 */
	let destination = $state<HeldBack | null>(null);
	/** The held way out waits for the running save. */
	let waiting = $state(false);
	/** Each wait has a number: "Stay" forgets it, so a late end of the save does nothing. */
	let waitNumber = 0;
	/** The save that runs is the one "Save and leave" started. */
	let ownSave = false;
	/** The window closes on a refusal: the focus goes to its message, not back to where it was. */
	let focusRefusal = false;

	const open = $derived(destination !== null || pending.waiting !== null);

	beforeNavigate((navigation) => {
		if (pending.leaving) return;
		const to = navigation.to?.url;
		const from = navigation.from?.url;
		// A save that met an expired session sends the person to the sign-in screen: it wins, nothing is held.
		if (pending.saving && session.user === null) return;
		const decision = leaveDecision({
			pending: pending.count,
			saving: pending.saving,
			type: navigation.type,
			sameScreen: !!to && !!from && to.pathname === from.pathname && to.search === from.search
		});
		if (decision === 'allow') return;
		navigation.cancel();
		if (decision === 'wait') {
			// A second way out replaces the first: one window, one navigation at the end.
			pending.settleWaiting(false);
			destination = heldBack(navigation);
			beginWait();
			return;
		}
		destination = heldBack(navigation);
	});

	// A way out already asked about (a link, or signing out) when a save starts behind the window: the window
	// turns into the waiting one. The save of "Save and leave" itself is not that: its window keeps its buttons.
	$effect(() => {
		const held = destination !== null || pending.waiting !== null;
		if (held && pending.saving && !ownSave && session.user !== null) beginWait();
	});

	$effect(() => {
		if (!shouldWarnOnUnload(pending.count, pending.saving)) return;
		const warn = (event: BeforeUnloadEvent) => {
			// Leaving for the confirmation at the provider: its window already said that the changes are lost.
			if (pending.leaving) return;
			event.preventDefault();
			// Older browsers need a value to show their warning.
			event.returnValue = '';
		};
		window.addEventListener('beforeunload', warn);
		return () => window.removeEventListener('beforeunload', warn);
	});

	async function goOn() {
		const target = destination;
		const action = pending.settleWaiting(true);
		destination = null;
		pending.leaving = true;
		try {
			if (action) await action();
			else
				await goOnTo(target, {
					history: (delta) => history.go(delta),
					// eslint-disable-next-line svelte/no-navigation-without-resolve -- the URL comes from a resolved navigation
					goto: (url) => goto(url)
				});
		} finally {
			pending.leaving = false;
		}
	}

	function stay() {
		destination = null;
		waiting = false;
		waitNumber++;
		pending.settleWaiting(false);
	}

	function beginWait() {
		if (waiting) return;
		waiting = true;
		const mine = ++waitNumber;
		void pending.whenSaved().then((saved) => {
			if (mine === waitNumber) void endWait(saved);
		});
	}

	/**
	 * The save a way out waited for has ended. `saved` is its answer: false when
	 * the page refused, even if the refusal left nothing on the list.
	 */
	async function endWait(saved: boolean) {
		waiting = false;
		const outcome = afterWait({
			pendingLeft: pending.count,
			signedIn: session.user !== null,
			saved
		});
		if (outcome === 'leave') {
			await goOn();
			return;
		}
		// What failed stays pending, with its message on the page: the person stays and sees it.
		focusRefusal = outcome === 'stay';
		stay();
	}

	async function saveAndLeave() {
		ownSave = true;
		let saved: boolean;
		try {
			saved = await pending.save();
		} finally {
			ownSave = false;
		}
		await endWait(saved);
	}

	/**
	 * Where the focus goes when the window closes on a refusal: the message the
	 * page that saved marked as its refusal (`data-save-refusal`), never an alert
	 * of the layout (the Entra ID secret banner); else the "Save" button of the bar.
	 */
	function closeFocus(event: Event) {
		if (!focusRefusal) return;
		focusRefusal = false;
		event.preventDefault();
		const message = [...document.querySelectorAll<HTMLElement>('[data-save-refusal]')].find(
			(element) => !element.closest('[role="dialog"]')
		);
		const target =
			message ??
			document.querySelector<HTMLElement>('[data-slot="save-bar"] [data-save-button]');
		if (!target) return;
		if (
			!target.hasAttribute('tabindex') &&
			!target.matches('button, a, input, select, textarea')
		) {
			target.setAttribute('tabindex', '-1');
		}
		target.focus();
	}

	function leaveWithoutSaving() {
		pending.discard();
		void goOn();
	}

	/**
	 * The window's code could not be fetched while a way out is held back. The
	 * person must not be stuck on the page: the browser's own question stands in
	 * for the window, with the same title. OK leaves without saving, Cancel stays.
	 * While a save runs the question only says so: OK waits, Cancel stays.
	 */
	function windowMissing() {
		if (!open) return;
		if (waiting) {
			// A save is running: nothing is dropped and nothing leaves now. The way out goes on, or not, when the save ends, as usual.
			if (!window.confirm(m.leave_saving_text())) stay();
			return;
		}
		if (window.confirm(m.leave_title())) leaveWithoutSaving();
		else stay();
	}
</script>

<Deferred
	load={() => import('./LeaveDialog.svelte')}
	now={open}
	onfail={windowMissing}
	props={{
		open,
		waiting,
		onstay: stay,
		ondiscard: leaveWithoutSaving,
		onsave: saveAndLeave,
		onclosefocus: closeFocus
	}}
/>
