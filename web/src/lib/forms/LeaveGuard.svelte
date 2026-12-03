<script lang="ts">
	import { beforeNavigate, goto } from '$app/navigation';
	import { Button, buttonVariants } from '#lib/components/ui/button/index.ts';
	import * as Dialog from '#lib/components/ui/dialog/index.ts';
	import { session } from '#lib/auth/session.svelte.ts';
	import * as m from '#lib/paraglide/messages.js';
	import { leaveDecision, shouldWarnOnUnload } from './guard.ts';
	import { pending } from './pending.svelte.ts';

	/*
	 * Mounted once, in the app shell, so every way out of a screen with pending
	 * changes goes through it: the tabs, the sidebar, the browser's back button.
	 * A navigation is cancelled and a three button dialog asks; the person
	 * then goes on to the original target, or stays. Signing out asks the same
	 * way (`pending.askBeforeLeaving`), before the session ends. Closing or reloading the
	 * tab is the browser's own warning (`beforeunload`), only while something
	 * is pending. Focus starts on "Stay", the choice that loses nothing.
	 */
	let destination = $state<URL | null>(null);
	let stayButton = $state<HTMLButtonElement | null>(null);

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
		if (to) destination = to;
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
			// eslint-disable-next-line svelte/no-navigation-without-resolve -- the URL comes from a resolved navigation
			else if (target) await goto(target);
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

	function focusStay(event: Event) {
		event.preventDefault();
		stayButton?.focus();
	}
</script>

<Dialog.Root
	{open}
	onOpenChange={(next) => {
		if (!next && !pending.saving) stay();
	}}
>
	<Dialog.Content onOpenAutoFocus={focusStay} showCloseButton={false}>
		<Dialog.Header>
			<Dialog.Title>{m.leave_title()}</Dialog.Title>
			<Dialog.Description>{m.leave_text()}</Dialog.Description>
		</Dialog.Header>
		<Dialog.Footer class="sm:flex-wrap">
			<Dialog.Close
				bind:ref={stayButton}
				disabled={pending.saving}
				class={buttonVariants({ variant: 'ghost' })}
			>
				{m.leave_stay()}
			</Dialog.Close>
			<Button variant="secondary" disabled={pending.saving} onclick={leaveWithoutSaving}>
				{m.leave_discard()}
			</Button>
			<Button loading={pending.saving} onclick={saveAndLeave}>{m.leave_save()}</Button>
		</Dialog.Footer>
	</Dialog.Content>
</Dialog.Root>
