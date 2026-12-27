<script lang="ts">
	import { toast } from 'svelte-sonner';
	import { api, ApiError } from '#lib/api/index.ts';
	import { isCancelled } from '#lib/api/client.ts';
	import type { AdminSettings } from '#lib/api/types.ts';
	import { browserZone, FOLLOW_MACHINE, machineText } from '#lib/admin/serverzone.ts';
	import ServerZoneSelect, {
		type ZoneChoice
	} from '#lib/components/admin/ServerZoneSelect.svelte';
	import { Skeleton } from '#lib/components/ui/skeleton/index.ts';
	import type { PendingGroup } from '#lib/forms/pending-group.svelte.ts';
	import { pending } from '#lib/forms/pending.svelte.ts';
	import * as m from '#lib/paraglide/messages.js';

	/*
	 * Administration > About, "Server time" (1.15, #168): the time zone the
	 * server writes its logs in and runs the automatic backup in. A draft until
	 * "Save", like the other settings (owner's decision, 2026-11-15). Calendar and
	 * Reminders do not read it: each person keeps the time of their own browser.
	 * When the zone changes and an automatic backup is set, a window says first
	 * that "02:00" stays "02:00" in the new zone, and when the next one runs
	 * (owner's decision, 2026-12-27). A notice offers the browser's zone when the
	 * server is at another time; it changes nothing by itself.
	 */
	let { group, onexpired }: { group?: PendingGroup; onexpired: () => void | Promise<void> } =
		$props();

	let settings = $state.raw<AdminSettings | null>(null);
	let draft = $state(FOLLOW_MACHINE);
	let failed = $state(false);
	const browser = browserZone();

	function load(next: AdminSettings) {
		settings = next;
		draft = next.timeZone ?? FOLLOW_MACHINE;
	}

	$effect(() => {
		api.adminSettings().then(load, (error: unknown) => {
			if (error instanceof ApiError && error.status === 401) void onexpired();
			else failed = true;
		});
	});

	/** A server before 1.15 sends nothing: the section is not shown. */
	const available = $derived(
		settings?.timeZone !== undefined && settings.timeZoneMachine !== undefined
	);
	const count = $derived(settings && available && draft !== settings.timeZone ? 1 : 0);

	const choices = $derived.by((): ZoneChoice[] => {
		if (!settings?.timeZoneMachine) return [];
		return [
			{
				value: FOLLOW_MACHINE,
				label: m.serverzone_machine({
					zone: machineText(settings.timeZoneMachine, browser)
				}),
				// Typing "paris" must find Europe/Paris, not "Like the machine (Europe/Paris)".
				search: m.serverzone_machine({ zone: '' })
			},
			...(settings.timeZones ?? []).map((name) => ({ value: name, label: name }))
		];
	});

	async function save() {
		if (!settings || !available) return;
		try {
			load({ ...settings, ...(await api.updateAdminSettings({ timeZone: draft })) });
			toast.success(m.serverzone_saved());
		} catch (error) {
			if (isCancelled(error)) return;
			if (error instanceof ApiError && error.status === 401) await onexpired();
			else toast.error(m.serverzone_save_failed());
			throw error;
		}
	}

	function discard() {
		if (settings) draft = settings.timeZone ?? FOLLOW_MACHINE;
	}

	$effect(() => {
		const source = {
			get count() {
				return count;
			},
			save,
			discard
		};
		return group ? group.add(source) : pending.register(source);
	});
</script>

<div id="server-time" class="mt-8 scroll-mt-4">
	{#if failed}
		<p role="alert" class="text-sm text-destructive">{m.serverzone_load_failed()}</p>
	{:else if !settings}
		<Skeleton class="h-32 w-full" />
	{:else if available}
		<section class="flex flex-col gap-4" aria-labelledby="server-time-title" data-server-time>
			<div>
				<h3 id="server-time-title" class="text-lg font-semibold">{m.serverzone_title()}</h3>
				<p class="text-sm text-muted-foreground">{m.serverzone_intro()}</p>
			</div>

			<div class="flex flex-col gap-2 rounded-lg border border-border p-4">
				<ServerZoneSelect
					id="server-time-field"
					label={m.serverzone_field()}
					{choices}
					bind:value={draft}
					describedby="server-time-help"
					disabled={pending.saving}
				/>
				<p id="server-time-help" class="text-sm text-muted-foreground">
					{m.serverzone_help()}
				</p>
			</div>
		</section>
	{/if}
</div>
