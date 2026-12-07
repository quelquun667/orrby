<script lang="ts">
	import { untrack } from 'svelte';
	import { api } from '#lib/api/index.ts';
	import type { Principal } from '#lib/api/types.ts';
	import { Input } from '#lib/components/ui/input/index.ts';
	import * as m from '#lib/paraglide/messages.js';

	/*
	 * A field that finds a group or a person by name (GET /principals?q=) and
	 * hands the one picked to the page. A combobox: the focus stays in the
	 * field, the arrows move over the results, Enter picks, Escape closes the
	 * list, Tab leaves. It never saves anything.
	 */
	let {
		label,
		exclude,
		onpick,
		disabled = false
	}: {
		label: string;
		/** True for a group or a person that is already chosen: it is not offered. */
		exclude: (principal: Principal) => boolean;
		onpick: (principal: Principal) => void;
		disabled?: boolean;
	} = $props();

	const uid = $props.id();
	const listId = `principals-${uid}`;
	const optionId = (index: number) => `${listId}-${index}`;
	const DELAY_MS = 250;

	let input = $state<HTMLInputElement | null>(null);
	let query = $state('');
	let found = $state.raw<Principal[]>([]);
	let open = $state(false);
	let searched = $state(false);
	let active = $state(-1);
	let timer: ReturnType<typeof setTimeout> | undefined;
	/** Which search is the last one asked for: an older answer is dropped. */
	let latest = 0;

	const offered = $derived(found.filter((p) => !exclude(p)));

	/** The field is being focused by the page, not by the person: its list stays shut. */
	let quiet = false;

	/**
	 * Puts the focus in the field (after a chosen group or person is removed).
	 * The list does not open by itself: it opens when the person types or
	 * presses the down arrow.
	 */
	export function focus() {
		quiet = true;
		try {
			input?.focus();
		} finally {
			quiet = false;
		}
	}

	async function search(text: string) {
		const mine = ++latest;
		try {
			const answer = await api.teams.access.principals(text.trim());
			if (mine !== latest) return;
			found = answer.principals;
		} catch {
			if (mine !== latest) return;
			found = [];
		}
		searched = true;
		active = -1;
	}

	function typed() {
		open = true;
		clearTimeout(timer);
		timer = setTimeout(() => void search(query), DELAY_MS);
	}

	function opened() {
		if (disabled) return;
		open = true;
		if (!searched) void search(query);
	}

	function pick(principal: Principal) {
		onpick(principal);
		clearTimeout(timer);
		latest++;
		query = '';
		found = [];
		searched = false;
		open = false;
		active = -1;
	}

	function keydown(event: KeyboardEvent) {
		if (event.key === 'Escape') {
			// Closes the list only: the key does not reach the page behind.
			if (open) {
				event.preventDefault();
				event.stopPropagation();
				open = false;
				active = -1;
			}
		} else if (event.key === 'ArrowDown') {
			event.preventDefault();
			if (!open) opened();
			else if (offered.length > 0) active = Math.min(active + 1, offered.length - 1);
		} else if (event.key === 'ArrowUp') {
			event.preventDefault();
			if (open && offered.length > 0) active = Math.max(active - 1, 0);
		} else if (event.key === 'Enter') {
			// Never submits a form around the field.
			event.preventDefault();
			if (open && active >= 0 && offered[active]) pick(offered[active]);
		}
	}

	$effect(() => () => {
		untrack(() => clearTimeout(timer));
	});

	const nameOf = (p: Principal) =>
		p.kind === 'group' ? m.access_group({ name: p.name }) : p.name;
</script>

<div class="grid gap-1.5">
	<label class="grid gap-1 text-sm">
		<span class="font-semibold">{label}</span>
		<Input
			bind:ref={input}
			type="text"
			role="combobox"
			autocomplete="off"
			maxlength={64}
			{disabled}
			aria-expanded={open && searched}
			aria-controls={open && searched && offered.length > 0 ? listId : undefined}
			aria-autocomplete="list"
			aria-activedescendant={open && active >= 0 ? optionId(active) : undefined}
			bind:value={query}
			oninput={typed}
			onfocus={() => {
				if (!quiet) opened();
			}}
			onblur={() => {
				open = false;
				active = -1;
			}}
			onkeydown={keydown}
		/>
	</label>
	<p class="sr-only" role="status">
		{#if open && searched}{m.addons_access_results({ count: offered.length })}{/if}
	</p>
	{#if open && searched}
		{#if offered.length === 0}
			<p class="text-sm text-muted-foreground">{m.addons_access_none_found()}</p>
		{:else}
			<ul
				id={listId}
				role="listbox"
				aria-label={label}
				class="max-h-56 overflow-y-auto rounded-md border border-border bg-card p-1"
			>
				{#each offered as principal, index (principal.kind + principal.id)}
					<!-- The keyboard works from the field (the arrows and Enter); the pointer picks here without moving the focus. -->
					<!-- svelte-ignore a11y_click_events_have_key_events -->
					<li
						id={optionId(index)}
						role="option"
						tabindex="-1"
						aria-selected={index === active}
						class="rounded flex min-h-9 cursor-pointer items-center px-2 py-1.5 hover:bg-secondary pointer-coarse:min-h-11 {index ===
						active
							? 'bg-primary-soft'
							: ''}"
						onmousedown={(event) => event.preventDefault()}
						onclick={() => pick(principal)}
					>
						{nameOf(principal)}
					</li>
				{/each}
			</ul>
		{/if}
	{/if}
</div>
