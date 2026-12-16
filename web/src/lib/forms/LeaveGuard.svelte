<script lang="ts">
	import { beforeNavigate, goto } from '$app/navigation';
	import Deferred from '#lib/components/app/Deferred.svelte';
	import { session } from '#lib/auth/session.svelte.ts';
	import * as m from '#lib/paraglide/messages.js';
	import { goOnTo, heldBack, leaveDecision, shouldWarnOnUnload, type HeldBack } from './guard.ts';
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
	 */
	let destination = $state<HeldBack | null>(null);

	const open = $derived(destination !== null || pending.waiting !== null);

	beforeNavigate((navigation) => {
		if (pending.leaving) return;
		const to = navigation.to?.url;
		const from = navigation.from?.url;
		const decision = leaveDecision({
			pending: pending.count,
			type: navigation.type,
			sameScreen: !!to && !!from && to.pathname === from.pathname && to.search === from.search
		});
		if (decision === 'allow') return;
		navigation.cancel();
		destination = heldBack(navigation);
	});

	$effect(() => {
		if (!shouldWarnOnUnload(pending.count)) return;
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
		pending.settleWaiting(false);
	}

	async function saveAndLeave() {
		// A save that met an expired session already sent the person to the
		// sign-in screen: there is nowhere left to go on to.
		if ((await pending.save()) && session.user) await goOn();
		// What failed stays pending, with its message on the page: the person stays.
		else stay();
	}

	function leaveWithoutSaving() {
		pending.discard();
		void goOn();
	}

	/**
	 * The window's code could not be fetched while a way out is held back. The
	 * person must not be stuck on the page: the browser's own question stands in
	 * for the window, with the same title. OK leaves without saving, Cancel stays.
	 */
	function windowMissing() {
		if (!open) return;
		if (window.confirm(m.leave_title())) leaveWithoutSaving();
		else stay();
	}
</script>

<Deferred
	load={() => import('./LeaveDialog.svelte')}
	now={open}
	onfail={windowMissing}
	props={{ open, onstay: stay, ondiscard: leaveWithoutSaving, onsave: saveAndLeave }}
/>
