<script lang="ts">
	import { goto } from '$app/navigation';
	import { resolve } from '$app/paths';
	import { api, ApiError, MOCK_API, type AdminAbout } from '#lib/api/index.ts';
	import { session } from '#lib/auth/session.svelte.ts';
	import { Button } from '#lib/components/ui/button/index.ts';
	import { Skeleton } from '#lib/components/ui/skeleton/index.ts';
	import ServerZoneSection from '#lib/components/admin/ServerZoneSection.svelte';
	import UpdatesSection from '#lib/components/admin/UpdatesSection.svelte';
	import { PendingGroup } from '#lib/forms/pending-group.svelte.ts';
	import { pending } from '#lib/forms/pending.svelte.ts';
	import SaveBar from '#lib/forms/SaveBar.svelte';
	import * as m from '#lib/paraglide/messages.js';

	/*
	 * Administration > About: the version this process runs, its data folder
	 * and the schema of its database, read from the server (GET /admin/about).
	 * The upgrade guide sends people here to note the version they run.
	 * 1.2: "Updates", the check for a new version (UpdatesSection).
	 * 1.15: "Server time", the time zone of the logs and of the backup (ServerZoneSection).
	 */
	let status = $state<'loading' | 'ready' | 'error'>('loading');
	let about = $state<AdminAbout | null>(null);

	// The Save bar knows one source: the sections with pending changes share one group.
	const group = new PendingGroup();
	$effect(() => pending.register(group));

	async function expired() {
		session.expire();
		await goto(resolve('/login'));
	}

	async function load() {
		status = 'loading';
		try {
			about = await api.adminAbout();
			status = 'ready';
		} catch (error) {
			if (error instanceof ApiError && error.status === 401) {
				session.expire();
				await goto(resolve('/login'));
			} else status = 'error';
		}
	}
	$effect(() => {
		void load();
	});
</script>

<section class="max-w-2xl" aria-labelledby="about-title">
	<h2 id="about-title" class="text-xl font-bold">{m.admin_about_title()}</h2>
	{#if status === 'loading'}
		<div class="mt-4 flex flex-col gap-3" aria-busy="true">
			<Skeleton class="h-12 w-full" />
			<Skeleton class="h-12 w-full" />
			<Skeleton class="h-12 w-full" />
		</div>
	{:else if status === 'error' || !about}
		<div
			class="mt-4 flex flex-wrap items-center gap-3 rounded-lg border border-border-strong p-3"
		>
			<p role="alert" class="flex-1">{m.admin_about_error()}</p>
			<Button variant="secondary" size="sm" onclick={load}>{m.action_retry()}</Button>
		</div>
	{:else}
		<dl class="mt-4 divide-y divide-border rounded-lg border border-border bg-card">
			<div class="flex flex-wrap justify-between gap-x-4 gap-y-1 px-4 py-3">
				<dt class="text-muted-foreground">{m.admin_about_version()}</dt>
				<dd class="font-semibold tabular-nums">{about.version}</dd>
			</div>
			<div class="flex flex-wrap justify-between gap-x-4 gap-y-1 px-4 py-3">
				<dt class="text-muted-foreground">{m.admin_about_data()}</dt>
				<dd class="font-mono text-sm">{about.dataDir}</dd>
			</div>
			<div class="flex flex-wrap justify-between gap-x-4 gap-y-1 px-4 py-3">
				<dt class="text-muted-foreground">{m.admin_about_schema()}</dt>
				<dd class="font-semibold tabular-nums">{about.schemaVersion}</dd>
			</div>
			{#if MOCK_API}
				<div class="flex flex-wrap justify-between gap-x-4 gap-y-1 px-4 py-3">
					<dt class="text-muted-foreground">{m.admin_about_mode()}</dt>
					<dd class="font-semibold">{m.admin_about_mock()}</dd>
				</div>
			{/if}
		</dl>
		{#if about.updates}
			<UpdatesSection updates={about.updates} {group} onexpired={expired} />
		{/if}
		<ServerZoneSection {group} onexpired={expired} />
	{/if}
</section>

<SaveBar />
