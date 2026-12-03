<script lang="ts">
	import { api } from '#lib/api/index.ts';
	import type { Group, User } from '#lib/api/types.ts';
	import type { UserSection } from '#lib/admin/user-sections.ts';
	import { userGroupsPatch } from '#lib/admin/teams-pending.ts';
	import * as m from '#lib/paraglide/messages.js';

	/*
	 * Users page, v0.6: the groups of each person (`groupIds`, #272). This
	 * file belongs to #272 alone. It keeps its own pending changes and hands
	 * them to the page through `section` (see #lib/admin/user-sections.ts).
	 * Only local groups are chosen here: a directory group's members come
	 * from the directory.
	 */
	let { users, section = $bindable() }: { users: readonly User[]; section?: UserSection } =
		$props();

	let groups = $state<Group[]>([]);
	// The local groups wanted for a person, by user id; absent: as saved.
	let wanted = $state<Record<number, number[]>>({});

	$effect(() => {
		api.teams.groups.listGroups().then(
			(answer) => (groups = answer.groups.filter((g) => g.source === 'local')),
			() => (groups = [])
		);
	});

	const local = $derived(new Set(groups.map((g) => g.id)));
	const savedOf = (u: User) => (u.groupIds ?? []).filter((id) => local.has(id));
	const current = (u: User) => wanted[u.id] ?? savedOf(u);
	const patchOf = (u: User) => userGroupsPatch(savedOf(u), wanted[u.id]);
	const count = $derived(users.filter((u) => patchOf(u) !== undefined).length);

	function toggle(u: User, id: number) {
		const now = current(u);
		wanted[u.id] = now.includes(id) ? now.filter((x) => x !== id) : [...now, id];
	}

	// A filter on the people: one row each, the groups as chips (#272).
	let filter = $state('');
	const shown = $derived(
		filter.trim()
			? users.filter((u) => u.username.toLowerCase().includes(filter.trim().toLowerCase()))
			: users
	);

	$effect(() => {
		section = {
			get count() {
				return count;
			},
			patchFor(userId) {
				const u = users.find((x) => x.id === userId);
				return u ? patchOf(u) : undefined;
			},
			settle(userIds) {
				for (const id of userIds) delete wanted[id];
			},
			discard() {
				wanted = {};
			}
		};
	});
</script>

{#if groups.length > 0}
	<section aria-labelledby="user-groups-title" class="mt-6 grid gap-3">
		<div>
			<h3 id="user-groups-title" class="text-lg font-bold">{m.groups_users_title()}</h3>
			<p class="text-sm text-muted-foreground">{m.groups_users_hint()}</p>
		</div>
		<label class="grid gap-1 text-sm md:max-w-sm">
			<span>{m.groups_users_filter()}</span>
			<input
				type="search"
				class="h-9 rounded-md border border-border-strong bg-background px-3"
				autocomplete="off"
				bind:value={filter}
			/>
		</label>
		<ul class="grid gap-2">
			{#each shown as u (u.id)}
				<li
					class="grid gap-2 rounded-lg border border-border bg-card p-3 md:grid-cols-[12rem_1fr]"
				>
					<span class="font-semibold">
						{u.username}
						{#if patchOf(u)}
							<span class="rounded ms-1 bg-warning-soft px-1.5 text-xs">
								{m.admin_badge_changed()}
							</span>
						{/if}
					</span>
					<fieldset class="flex flex-wrap gap-2">
						<legend class="sr-only">{m.groups_users_of({ name: u.username })}</legend>
						{#each groups as g (g.id)}
							<label
								class="inline-flex min-h-9 cursor-pointer items-center gap-2 rounded-full border border-border px-3 text-sm has-[:checked]:border-primary has-[:checked]:bg-primary-soft pointer-coarse:min-h-11"
							>
								<input
									type="checkbox"
									class="size-4 accent-primary"
									checked={current(u).includes(g.id)}
									disabled={g.source !== 'local'}
									onchange={() => toggle(u, g.id)}
								/>
								{g.name}
							</label>
						{/each}
					</fieldset>
				</li>
			{/each}
		</ul>
	</section>
{/if}
