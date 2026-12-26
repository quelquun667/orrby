<script lang="ts">
	import { resolve } from '$app/paths';
	import { api } from '#lib/api/index.ts';
	import type { User, UserAddonsResponse } from '#lib/api/types.ts';
	import { textOf } from '#lib/addons/text.ts';
	import * as m from '#lib/paraglide/messages.js';

	/*
	 * Users page, 1.7.0 (#78): which components each person can use, read
	 * only. A person's line opens to the list, read from
	 * GET /admin/users/{id}/addons when it opens (so it is never older than
	 * the click). Nothing is saved here and the page has nothing pending
	 * for it: the lists are changed in Administration > Components.
	 */
	let { users }: { users: readonly User[] } = $props();

	type Reading =
		| { state: 'loading' }
		| { state: 'error' }
		| { state: 'ready'; addons: UserAddonsResponse['addons'] };

	let readings = $state.raw<Record<number, Reading>>({});

	/** The name of a component by its message key (`addon_<id>_name`); an id this version does not know is shown as it is. */
	const nameOf = (id: string) => textOf(`addon_${id}_name`, id);

	async function read(user: User) {
		if (readings[user.id]?.state === 'loading') return;
		readings = { ...readings, [user.id]: { state: 'loading' } };
		try {
			const answer = await api.userAddons(user.id);
			readings = { ...readings, [user.id]: { state: 'ready', addons: answer.addons } };
		} catch {
			readings = { ...readings, [user.id]: { state: 'error' } };
		}
	}

	const list = (addons: UserAddonsResponse['addons'], allowed: boolean) =>
		addons
			.filter((a) => a.allowed === allowed)
			.map((a) => nameOf(a.id))
			.join(', ');
</script>

{#if users.length > 0}
	<section aria-labelledby="user-addons-title" class="mt-6 grid gap-3">
		<div>
			<h3 id="user-addons-title" class="text-lg font-bold">{m.users_addons_title()}</h3>
			<p class="text-sm text-muted-foreground">{m.users_addons_hint()}</p>
		</div>
		<ul class="grid gap-2">
			{#each users as user (user.id)}
				{const reading = $derived(readings[user.id])}
				<li class="rounded-lg border border-border bg-card" data-user-addons={user.id}>
					<details
						ontoggle={(event) => {
							if (event.currentTarget.open) void read(user);
						}}
					>
						<summary
							class="flex min-h-11 cursor-pointer items-center px-3 py-2 font-semibold"
						>
							{user.username}
						</summary>
						<div class="grid gap-1.5 border-t border-border px-3 py-3 text-sm">
							{#if reading?.state === 'ready'}
								{#if reading.addons.length === 0}
									<p>{m.users_addons_none()}</p>
								{:else}
									{#if list(reading.addons, true) !== ''}
										<p data-can>
											{m.users_addons_can({
												names: list(reading.addons, true)
											})}
										</p>
									{/if}
									{#if list(reading.addons, false) !== ''}
										<p data-cannot>
											{m.users_addons_cannot({
												names: list(reading.addons, false)
											})}
										</p>
									{/if}
								{/if}
								<p>
									<a
										class="font-semibold text-primary-ink underline underline-offset-2"
										href={resolve('/(app)/admin/components')}
									>
										{m.users_addons_change()}
									</a>
								</p>
							{:else if reading?.state === 'error'}
								<p role="alert">{m.users_addons_error()}</p>
								<p>
									<button
										type="button"
										class="min-h-11 rounded-md border border-border px-3 font-semibold hover:bg-muted"
										onclick={() => void read(user)}
									>
										{m.action_retry()}
									</button>
								</p>
							{:else}
								<p role="status" aria-busy="true">{m.users_addons_loading()}</p>
							{/if}
						</div>
					</details>
				</li>
			{/each}
		</ul>
	</section>
{/if}
