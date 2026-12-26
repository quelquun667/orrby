<script lang="ts">
	import { capturePointer } from '#lib/pointer-capture.ts';
	import MoveHorizontalIcon from '@lucide/svelte/icons/move-horizontal';
	import RotateCcwIcon from '@lucide/svelte/icons/rotate-ccw';
	import RotateCwIcon from '@lucide/svelte/icons/rotate-cw';
	import SendIcon from '@lucide/svelte/icons/send';
	import { MediaQuery } from 'svelte/reactivity';
	import { percent } from '#lib/addons/devices/rules.ts';
	import { devices } from '#lib/addons/devices/shared.svelte.ts';
	import type { DevicesStore } from '#lib/addons/devices/store.svelte.ts';
	import { fateText, refusalText } from '#lib/addons/devices/texts.ts';
	import type { Device } from '#lib/addons/devices/types.ts';
	import { Button } from '#lib/components/ui/button/index.ts';
	import {
		deviceKind,
		isBehind,
		relayOf,
		ringOf,
		slotAngle,
		slotPoint,
		CENTER
	} from '#lib/home/devices.ts';
	import { dragRotation, type Rotation } from '#lib/home/model.ts';
	import { formatRelativeTime } from '#lib/i18n/format.ts';
	import { getLocale } from '#lib/i18n/locale.ts';
	import * as m from '#lib/paraglide/messages.js';
	import { shell } from '#lib/shell/shell.svelte.ts';
	import { cn } from '#lib/utils.ts';

	/*
	 * The "Devices" block of the home page: the server in 3D at the centre and
	 * the account's devices around it, each a button (Enter or a tap chooses a
	 * file to send to it; a file dropped on it is sent at once). A send is shown
	 * going through the server: a dashed route from this device to the server
	 * and on to the target, and a dot that travels while the bytes go up. The
	 * ring turns when dragged (same rules as the "Space" box); with reduced
	 * motion it stays still and nothing travels.
	 *
	 * It reads the one Devices store of the browser, started by the component's
	 * host (DevicesHost), and sends with the store's own functions, as the
	 * Devices dialog does. Its code is its own chunk: HomePage loads it only
	 * when the layout shows the block and the component is added.
	 */
	let { store = devices }: { store?: DevicesStore } = $props();

	const reduced = new MediaQuery('(prefers-reduced-motion: reduce)');
	const locale = getLocale();
	/** A little less tilted than the "Space" box: the devices stand upright on the ring. */
	const START: Rotation = { turn: 0, tilt: 52 };

	let rotation = $state<Rotation>(START);
	let dragging = $state(false);
	let drag: { x: number; y: number; from: Rotation; moved: boolean } | null = null;
	/** The device the pointer or the focus is on, and the one a file is dragged over. */
	let hot = $state<string | null>(null);
	let over = $state<string | null>(null);
	let picker = $state<HTMLInputElement | null>(null);
	let pickFor: Device | null = null;

	const turn = $derived(reduced.current ? START.turn : rotation.turn);
	const tilt = $derived(reduced.current ? START.tilt : rotation.tilt);
	const ring = $derived(ringOf(store.me, store.others));
	const slots = $derived(
		ring.shown.map((device, i) => {
			const angle = slotAngle(i, ring.shown.length);
			return {
				device,
				angle,
				...slotPoint(angle),
				kind: deviceKind(device.name),
				mine: device.id === store.me?.id
			};
		})
	);
	const relay = $derived(relayOf(store.outgoing));
	const route = $derived.by(() => {
		if (!relay) return null;
		const from = slots.find((s) => s.mine);
		if (!from) return null;
		const to = slots.find((s) => s.device.id === relay.row.toId) ?? null;
		return { from, to };
	});
	/**
	 * The send the line under the scene tells about: the one the route and the dot
	 * show, else a refusal still to be read. A send that ended well (saved,
	 * downloaded, declined, expired) gives the line back to the help.
	 */
	const row = $derived.by(() => {
		if (relay) return relay.row;
		const last = store.outgoing.at(-1);
		return last?.phase === 'failed' ? last : null;
	});
	/** The progress of a send, kept out of the live region: it changes at every step. */
	const progress = $derived(row?.phase === 'sending' ? share(row) : null);

	function statusOf(device: Device, mine: boolean): string {
		if (mine) return m.addon_devices_this();
		if (device.online) return m.addon_devices_online();
		return m.addon_devices_last_seen({
			when: formatRelativeTime(new Date(device.lastSeenAt), new Date(store.now), locale)
		});
	}

	function share(row: { sent: number; size: number }): string {
		return new Intl.NumberFormat(locale, { style: 'percent' }).format(
			percent(row.sent, row.size) / 100
		);
	}

	/** What the line under the scene says: a file on its way, a drop, or how to use the block. */
	const foot = $derived.by(() => {
		const target = over ? ring.shown.find((d) => d.id === over) : undefined;
		if (target) return m.addon_devices_drop_here({ name: target.name });
		if (row) {
			if (row.phase === 'sending')
				return m.home_devices_relay({ name: row.name, device: row.toName });
			if (row.phase === 'failed') return refusalText(row.name, row.refusal);
			return `${row.name} : ${fateText(row.phase, row.toName)}`;
		}
		if (store.failure === 'too_many') return m.addon_devices_too_many();
		if (!store.me) return m.addon_devices_connecting();
		if (store.others.length === 0) return m.addon_devices_none_other();
		return shell.isPhone ? m.home_devices_hint_touch() : m.home_devices_hint();
	});

	function down(event: PointerEvent): void {
		if (event.button !== 0 || reduced.current) return;
		// A press on a device is a click, not a drag: it never starts one.
		if ((event.target as Element | null)?.closest('button')) return;
		drag = { x: event.clientX, y: event.clientY, from: rotation, moved: false };
	}

	function move(event: PointerEvent): void {
		if (!drag) return;
		const dx = event.clientX - drag.x;
		const dy = event.clientY - drag.y;
		if (!drag.moved && Math.abs(dx) + Math.abs(dy) > 4) {
			drag.moved = true;
			dragging = true;
			capturePointer(event.currentTarget as Element, event.pointerId);
		}
		if (drag.moved) rotation = dragRotation(drag.from, dx, dy, reduced.current);
	}

	function up(): void {
		drag = null;
		dragging = false;
	}

	function turnBy(degrees: number): void {
		rotation = { ...rotation, turn: rotation.turn + degrees };
	}

	function dragsFiles(event: DragEvent): boolean {
		return event.dataTransfer?.types.includes('Files') ?? false;
	}

	/** A file dragged over a device (not this one): it is the target. */
	function hover(device: Device, event: DragEvent): void {
		if (!dragsFiles(event) || device.id === store.me?.id) return;
		event.preventDefault();
		over = device.id;
	}

	function leave(device: Device, event: DragEvent): void {
		if (
			over === device.id &&
			!(event.currentTarget as Element).contains(event.relatedTarget as Node | null)
		)
			over = null;
	}

	function drop(device: Device, event: DragEvent): void {
		if (device.id === store.me?.id || !dragsFiles(event)) return;
		event.preventDefault();
		over = null;
		const files = [...(event.dataTransfer?.files ?? [])];
		if (files.length > 0) void store.sendFiles(device, files);
	}

	function choose(device: Device): void {
		if (device.id === store.me?.id) return;
		pickFor = device;
		picker?.click();
	}

	function chosen(): void {
		const files = [...(picker?.files ?? [])];
		if (pickFor && files.length > 0) void store.sendFiles(pickFor, files);
		if (picker) picker.value = '';
	}
</script>

<section
	aria-label={m.home_devices_title()}
	class="flex h-full flex-col"
	data-devices-block
	style:--tilt="{tilt}deg"
>
	<div>
		<h2 class="text-base font-bold">{m.home_devices_title()}</h2>
		<p class="text-sm text-muted-foreground">{m.home_devices_sub()}</p>
	</div>

	<!-- The plane turns when dragged (a pointer gesture); the keyboard turns it with the two buttons below. -->
	<div
		role="group"
		aria-label={m.home_devices_scene()}
		class={cn(
			'scene relative min-h-[376px] flex-1 select-none',
			reduced.current ? 'cursor-default' : dragging ? 'cursor-grabbing' : 'cursor-grab'
		)}
		onpointerdown={down}
		onpointermove={move}
		onpointerup={up}
		onpointercancel={up}
	>
		<div class="plane" style:transform="rotateX({tilt}deg)">
			<div class="pad" aria-hidden="true"></div>
			<div class="pad-ring" aria-hidden="true"></div>
			<div class="dv-ring-2" aria-hidden="true"></div>
			<div class="ticks" aria-hidden="true"></div>
			<div class="dv-ring" aria-hidden="true"></div>

			<div class="slot" style:left="{CENTER}px" style:top="{CENTER}px" aria-hidden="true">
				<div
					class="dv-shadow"
					style="left: -46px; top: -30px; width: 92px; height: 60px"
				></div>
				<div class="up" style="left: -70px; width: 140px; height: 110px">
					<div class="mdl srv-mdl">
						<div
							class="bx srv"
							style="--w: 48px; --h: 68px; --d: 46px; left: -24px; bottom: 0"
						>
							<i class="fr">
								<span class="srv-brand">
									<svg viewBox="0 0 24 24" aria-hidden="true">
										<circle
											cx="12"
											cy="12"
											r="9"
											fill="none"
											stroke="currentColor"
											stroke-width="3"
										></circle><circle cx="12" cy="12" r="4" fill="currentColor"
										></circle>
									</svg>Orrby
								</span><span class="bay"></span><span class="bay"></span><span
									class="bay"
								></span><span class="srv-foot">
									<b></b><span class={cn('led', relay?.moving && 'busy')}></span>
								</span>
							</i>
							<i class="rt"></i>
							<i class="tp"></i>
						</div>
					</div>
				</div>
			</div>

			<div class="orbit" style:transform="rotateZ({turn}deg)" class:dragging>
				{#if route && relay}
					<svg class={cn('route', !relay.moving && 'wait')} aria-hidden="true" data-route>
						<line x1={route.from.x} y1={route.from.y} x2={CENTER} y2={CENTER}></line>
						{#if route.to}
							<line x1={CENTER} y1={CENTER} x2={route.to.x} y2={route.to.y}></line>
						{/if}
					</svg>
					<span
						class={cn('pulse', relay.moving && !reduced.current ? 'go' : 'hold')}
						data-pulse
						aria-hidden="true"
						style="--ax: {route.from.x}px; --ay: {route.from
							.y}px; --hx: {CENTER}px; --hy: {CENTER}px; --tx: {route.to?.x ??
							CENTER}px; --ty: {route.to?.y ?? CENTER}px"
					></span>
				{/if}
				{#each slots as slot (slot.device.id)}
					{const device = $derived(slot.device)}
					{const status = $derived(statusOf(device, slot.mine))}
					<div class="slot" style:left="{slot.x}px" style:top="{slot.y}px">
						<div
							class="ctr"
							style:transform="rotateZ({-turn}deg)"
							class:dragging
							role="presentation"
							ondragenter={(event) => hover(device, event)}
							ondragover={(event) => hover(device, event)}
							ondragleave={(event) => leave(device, event)}
							ondrop={(event) => drop(device, event)}
						>
							<!-- A click on the model is a click on the button below, which is the keyboard's way in. -->
							<!-- svelte-ignore a11y_click_events_have_key_events, a11y_no_static_element_interactions -->
							<div
								class={cn(
									'dv',
									slot.mine && 'me',
									!device.online && !slot.mine && 'off',
									(hot === device.id || over === device.id) && 'hot',
									over === device.id && 'target'
								)}
								data-device={device.id}
								data-kind={slot.kind}
								onclick={() => choose(device)}
								onpointerenter={() => (hot = device.id)}
								onpointerleave={() => (hot = null)}
							>
								<div class="dv-shadow"></div>
								<div class="halo"></div>
								<div class="up">
									<div class="mdl">
										{#if slot.kind === 'phone'}
											<div
												class="bx slate"
												style="--w: 28px; --h: 54px; --d: 4px; left: -14px; bottom: 0; transform-origin: 50% 100%; transform: rotateX(8deg)"
											>
												<i class="fr">
													<span class="scr">
														<b class="s-bar"></b><b></b><b
															class="s-short"
														></b><b class="s-card"></b><b></b><b
															class="s-short"
														></b>
													</span>
												</i><i class="rt"></i><i class="tp"></i>
											</div>
										{:else if slot.kind === 'tab'}
											<div
												class="bx slate"
												style="--w: 44px; --h: 56px; --d: 4px; left: -22px; bottom: 0; transform-origin: 50% 100%; transform: rotateX(10deg)"
											>
												<i class="fr">
													<span class="scr">
														<b class="s-bar"></b><b class="s-grid">
															<u></u><u></u><u></u><u></u><u></u><u
															></u>
														</b><b class="s-short"></b>
													</span>
												</i><i class="rt"></i><i class="tp"></i>
											</div>
										{:else if slot.kind === 'laptop'}
											<div
												class="bx deck"
												style="--w: 66px; --h: 4px; --d: 44px; left: -33px; bottom: 0"
											>
												<i class="fr"></i><i class="rt"></i><i class="tp"
												></i>
											</div>
											<div
												class="bx slate"
												style="--w: 66px; --h: 42px; --d: 3px; left: -33px; bottom: 4px; transform-origin: 50% 100%; transform: translateZ(-20px) rotateX(15deg)"
											>
												<i class="fr">
													<span class="scr">
														<b class="s-bar"></b><b></b><b
															class="s-short"
														></b><b class="s-card"></b>
													</span>
												</i><i class="rt"></i><i class="tp"></i>
											</div>
										{:else}
											<div
												class="bx alu"
												style="--w: 32px; --h: 3px; --d: 22px; left: -16px; bottom: 0"
											>
												<i class="fr"></i><i class="rt"></i><i class="tp"
												></i>
											</div>
											<div
												class="bx alu"
												style="--w: 7px; --h: 15px; --d: 4px; left: -3.5px; bottom: 3px; transform: translateZ(-5px)"
											>
												<i class="fr"></i><i class="rt"></i><i class="tp"
												></i>
											</div>
											<div
												class="bx slate"
												style="--w: 70px; --h: 44px; --d: 4px; left: -35px; bottom: 16px; transform: translateZ(-2px)"
											>
												<i class="fr">
													<span class="scr">
														<b class="s-bar"></b><b class="s-grid">
															<u></u><u></u><u></u><u></u><u></u><u
															></u>
														</b><b class="s-short"></b>
													</span>
												</i><i class="rt"></i><i class="tp"></i>
											</div>
										{/if}
									</div>
								</div>
							</div>
							<div
								class={cn(
									'lab',
									isBehind(slot.angle, turn) && 'bk',
									(hot === device.id || over === device.id) && 'hot',
									!device.online && !slot.mine && 'off'
								)}
							>
								<button
									type="button"
									class="lab-btn"
									data-device-button={device.id}
									aria-disabled={slot.mine || undefined}
									aria-label={slot.mine
										? m.home_devices_this_label({ name: device.name })
										: `${m.addon_devices_send_file_to({ name: device.name })}, ${status}`}
									onclick={() => choose(device)}
									onfocus={() => (hot = device.id)}
									onblur={() => (hot = null)}
									onpointerenter={() => (hot = device.id)}
									onpointerleave={() => (hot = null)}
								>
									<span class="lab-n">{device.name}</span>
									<span class="lab-s"><span class="sdot"></span>{status}</span>
								</button>
							</div>
						</div>
					</div>
				{/each}
			</div>
		</div>
		{#if !reduced.current}
			<div
				class="absolute right-0 bottom-0 flex items-center gap-1 text-sm text-muted-foreground"
			>
				<MoveHorizontalIcon class="size-4" aria-hidden="true" />
				<span class="me-2">{m.home_drag_hint()}</span>
				<button
					type="button"
					aria-label={m.home_turn_left()}
					class="grid size-9 cursor-pointer place-items-center rounded-md text-muted-foreground hover:bg-accent hover:text-foreground"
					onclick={() => turnBy(-45)}
				>
					<RotateCcwIcon class="size-[18px]" aria-hidden="true" />
				</button>
				<button
					type="button"
					aria-label={m.home_turn_right()}
					class="grid size-9 cursor-pointer place-items-center rounded-md text-muted-foreground hover:bg-accent hover:text-foreground"
					onclick={() => turnBy(45)}
				>
					<RotateCwIcon class="size-[18px]" aria-hidden="true" />
				</button>
			</div>
		{/if}
	</div>

	<div class="flex items-center gap-2 text-sm text-muted-foreground">
		<SendIcon class="size-4 shrink-0" aria-hidden="true" />
		<span class="min-w-0 flex-1">
			<!-- Only the start and the end of a send are announced; the percentage is not part of it. -->
			<span aria-live="polite" data-devices-foot>{foot}</span>
			{#if progress}<span data-devices-progress>({progress})</span>{/if}
		</span>
		{#if ring.hidden > 0}
			<Button
				type="button"
				variant="ghost"
				size="sm"
				onclick={() => (store.dialogOpen = true)}
			>
				{m.home_devices_more({ count: ring.shown.length + ring.hidden })}
			</Button>
		{/if}
	</div>
	<input
		bind:this={picker}
		type="file"
		multiple
		class="hidden"
		tabindex="-1"
		aria-hidden="true"
		onchange={chosen}
	/>
</section>

<style>
	section {
		--dv-ring: #b9c3d1;
		--dv-tick: #a3aebe;
		--dv-metal: #eef1f5;
		--dv-metal-2: #d2d9e3;
		--dv-metal-3: #b8c2cf;
		--dv-bezel: #1d2534;
		--dv-edge: #56637a;
		--dv-scr: #f6f8fb;
		--dv-scr-line: #d5dce6;
		--dv-scr-off: #2a3342;
		--dv-srv: #f8fafc;
		--dv-srv-side: #d6dde7;
		--dv-srv-top: #e8edf3;
		--dv-srv-ink: #4f5a6e;
		--dv-bay: #e3e8ef;
		--dv-bay-in: #c4ccd8;
	}
	:global(.dark) section {
		--dv-ring: #3d4a5e;
		--dv-tick: #4c5a70;
		--dv-metal: #4a5668;
		--dv-metal-2: #35404f;
		--dv-metal-3: #28313e;
		--dv-bezel: #0a0e14;
		--dv-edge: #6b7890;
		--dv-scr: #1b2330;
		--dv-scr-line: #334054;
		--dv-scr-off: #10151d;
		--dv-srv: #3a4555;
		--dv-srv-side: #262f3c;
		--dv-srv-top: #4b5768;
		--dv-srv-ink: #c7d0dd;
		--dv-bay: #2a3341;
		--dv-bay-in: #1a212b;
	}
	.scene {
		perspective: 1100px;
		perspective-origin: 50% 26%;
		touch-action: pan-y;
	}
	.plane {
		position: absolute;
		left: 50%;
		top: 206px;
		width: 260px;
		height: 260px;
		margin: -130px 0 0 -130px;
		transform-style: preserve-3d;
		transition: transform 0.25s cubic-bezier(0.2, 0.8, 0.2, 1);
	}
	.orbit.dragging,
	.ctr.dragging {
		transition: none;
	}
	.dv-ring {
		position: absolute;
		inset: 0;
		border-radius: 50%;
		border: 1px solid var(--dv-ring);
	}
	.dv-ring-2 {
		position: absolute;
		inset: -14px;
		border-radius: 50%;
		border: 1px solid color-mix(in srgb, var(--dv-ring) 45%, transparent);
	}
	.ticks {
		position: absolute;
		inset: -7px;
		border-radius: 50%;
		background: repeating-conic-gradient(var(--dv-tick) 0deg 0.7deg, transparent 0.7deg 10deg);
		mask: radial-gradient(closest-side, transparent calc(100% - 5px), #000 calc(100% - 5px));
		opacity: 0.7;
	}
	.pad {
		position: absolute;
		left: 50%;
		top: 50%;
		width: 132px;
		height: 132px;
		margin: -66px 0 0 -66px;
		border-radius: 50%;
		background: radial-gradient(
			closest-side,
			color-mix(in srgb, var(--primary) 22%, transparent),
			color-mix(in srgb, var(--primary) 6%, transparent) 70%,
			transparent
		);
	}
	.pad-ring {
		position: absolute;
		left: 50%;
		top: 50%;
		width: 92px;
		height: 92px;
		margin: -46px 0 0 -46px;
		border-radius: 50%;
		border: 1px solid color-mix(in srgb, var(--primary) 40%, transparent);
	}
	.orbit {
		position: absolute;
		inset: 0;
		transform-style: preserve-3d;
		transition: transform 0.25s cubic-bezier(0.2, 0.8, 0.2, 1);
	}
	.ctr {
		position: absolute;
		left: 0;
		top: 0;
		width: 0;
		height: 0;
		transform-style: preserve-3d;
		transition: transform 0.25s cubic-bezier(0.2, 0.8, 0.2, 1);
	}
	.slot {
		position: absolute;
		width: 0;
		height: 0;
		transform-style: preserve-3d;
	}
	.dv {
		position: absolute;
		left: 0;
		top: 0;
		width: 0;
		height: 0;
		transform-style: preserve-3d;
		cursor: pointer;
	}
	.dv.me {
		cursor: default;
	}
	.dv-shadow {
		position: absolute;
		left: -38px;
		top: -20px;
		width: 76px;
		height: 40px;
		border-radius: 50%;
		background: radial-gradient(closest-side, var(--home-floor), transparent);
		pointer-events: none;
	}
	.halo {
		position: absolute;
		left: -44px;
		top: -44px;
		width: 88px;
		height: 88px;
		box-sizing: border-box;
		border-radius: 50%;
		border: 2px solid var(--primary);
		background: color-mix(in srgb, var(--primary) 14%, transparent);
		opacity: 0;
		transform: scale(0.7);
		transition:
			opacity 0.18s ease-out,
			transform 0.22s cubic-bezier(0.3, 1.4, 0.5, 1);
		pointer-events: none;
	}
	.dv.target .halo {
		opacity: 1;
		transform: scale(1);
	}
	.up {
		position: absolute;
		left: -60px;
		bottom: 0;
		width: 120px;
		height: 90px;
		transform-origin: 50% 100%;
		transform: rotateX(-90deg) scale(1.2);
		transform-style: preserve-3d;
		pointer-events: none;
	}
	.mdl {
		position: absolute;
		left: 50%;
		bottom: 0;
		width: 0;
		height: 0;
		transform-style: preserve-3d;
		transform: rotateY(-24deg);
		transition: transform 0.22s cubic-bezier(0.3, 1.35, 0.5, 1);
		pointer-events: auto;
	}
	.dv.hot:not(.me) .mdl {
		transform: translateY(-8px) rotateY(-24deg);
	}
	.dv.me .mdl {
		pointer-events: none;
	}
	.bx {
		position: absolute;
		transform-style: preserve-3d;
		width: var(--w);
		height: var(--h);
	}
	.bx > i {
		position: absolute;
		display: block;
		box-sizing: border-box;
		font-style: normal;
	}
	.bx > .fr {
		left: 0;
		top: 0;
		width: 100%;
		height: 100%;
		transform: translateZ(calc(var(--d) / 2));
	}
	.bx > .rt {
		top: 0;
		height: 100%;
		width: var(--d);
		left: calc(50% - var(--d) / 2);
		transform: rotateY(90deg) translateZ(calc(var(--w) / 2));
	}
	.bx > .tp {
		left: 0;
		width: 100%;
		height: var(--d);
		top: calc(50% - var(--d) / 2);
		transform: rotateX(90deg) translateZ(calc(var(--h) / 2));
	}
	.slate > .fr {
		border-radius: 5px;
		background: var(--dv-bezel);
		padding: 2px;
	}
	.slate > .rt,
	.slate > .tp {
		background: var(--dv-edge);
	}
	.scr {
		display: flex;
		flex-direction: column;
		gap: 3px;
		width: 100%;
		height: 100%;
		box-sizing: border-box;
		padding: 5px 4px;
		border-radius: 3px;
		background: var(--dv-scr);
		overflow: hidden;
	}
	.scr b {
		display: block;
		flex: none;
		height: 3px;
		border-radius: 2px;
		background: var(--dv-scr-line);
	}
	.scr .s-bar {
		height: 5px;
		width: 62%;
		background: var(--primary);
	}
	.scr .s-short {
		width: 70%;
	}
	.scr .s-card {
		height: 12px;
		border-radius: 2px;
		background: color-mix(in srgb, var(--primary) 22%, var(--dv-scr));
	}
	.scr .s-grid {
		height: auto;
		flex: 1;
		display: grid;
		grid-template-columns: repeat(3, minmax(0, 1fr));
		gap: 2px;
		background: transparent;
	}
	.scr .s-grid u {
		display: block;
		border-radius: 2px;
		background: color-mix(in srgb, var(--primary) 18%, var(--dv-scr-line));
	}
	.dv.off .scr {
		background: var(--dv-scr-off);
	}
	.dv.off .scr b {
		visibility: hidden;
	}
	.alu > .fr,
	.alu > .rt {
		background: var(--dv-metal-2);
	}
	.alu > .tp {
		background: var(--dv-metal);
	}
	.deck > .tp {
		background: var(--dv-metal);
		background-image:
			repeating-linear-gradient(90deg, transparent 0 5px, var(--dv-metal-2) 5px 6px),
			repeating-linear-gradient(0deg, transparent 0 5px, var(--dv-metal-2) 5px 6px);
		background-size: 100% 60%;
		background-repeat: no-repeat;
		background-position: 50% 22%;
	}
	.deck > .fr,
	.deck > .rt {
		background: var(--dv-metal-3);
	}
	.srv > .fr {
		border-radius: 3px;
		background: var(--dv-srv);
		border: 1px solid var(--dv-srv-side);
		padding: 6px 6px 5px;
		display: flex;
		flex-direction: column;
		gap: 4px;
	}
	.srv > .rt {
		background: var(--dv-srv-side);
		background-image: repeating-linear-gradient(
			0deg,
			transparent 0 4px,
			rgb(0 0 0 / 0.08) 4px 6px
		);
		background-size: 60% 70%;
		background-position: 50% 50%;
		background-repeat: no-repeat;
	}
	.srv > .tp {
		background: var(--dv-srv-top);
	}
	.srv-brand {
		display: flex;
		align-items: center;
		gap: 3px;
		height: 10px;
		font-size: 7.5px;
		font-weight: 700;
		letter-spacing: 0.02em;
		color: var(--dv-srv-ink);
	}
	.srv-brand svg {
		width: 8px;
		height: 8px;
		color: var(--primary);
	}
	.bay {
		position: relative;
		display: block;
		height: 9px;
		border-radius: 2px;
		background: var(--dv-bay);
		box-shadow: inset 0 0 0 1px var(--dv-bay-in);
	}
	.bay::after {
		content: '';
		position: absolute;
		right: 3px;
		top: 3px;
		width: 3px;
		height: 3px;
		border-radius: 50%;
		background: var(--success);
	}
	.srv-foot {
		margin-top: auto;
		display: flex;
		align-items: center;
		justify-content: space-between;
	}
	.srv-foot b {
		display: block;
		width: 14px;
		height: 2px;
		border-radius: 1px;
		background: var(--dv-bay-in);
	}
	.led {
		display: block;
		width: 4px;
		height: 4px;
		border-radius: 50%;
		background: var(--success);
		box-shadow: 0 0 4px var(--success);
	}
	.led.busy {
		background: var(--primary);
		box-shadow: 0 0 6px var(--primary);
		animation: led 0.2s ease-out infinite alternate;
	}
	@keyframes led {
		from {
			opacity: 1;
		}
		to {
			opacity: 0.25;
		}
	}
	.lab {
		position: absolute;
		left: -80px;
		top: 0;
		width: 160px;
		display: flex;
		flex-direction: column;
		align-items: center;
		transform-origin: 50% 0;
		transform: rotateX(calc(-1 * var(--tilt))) translateY(8px);
		pointer-events: none;
	}
	.lab.bk {
		transform: rotateX(calc(-1 * var(--tilt))) translateY(calc(-100% - 78px));
	}
	.lab-btn {
		display: flex;
		flex-direction: column;
		align-items: center;
		max-width: 160px;
		padding: 2px 8px 3px;
		border: 0;
		border-radius: 6px;
		background: color-mix(in srgb, var(--card) 86%, transparent);
		color: var(--foreground);
		text-align: center;
		cursor: pointer;
		pointer-events: auto;
		transition: background-color 0.15s ease-out;
	}
	.lab-btn[aria-disabled='true'] {
		cursor: default;
	}
	.lab-btn:focus-visible {
		outline: 2px solid var(--ring);
		outline-offset: 1px;
	}
	.lab-n {
		font-size: 12.5px;
		font-weight: 600;
		line-height: 1.25;
		white-space: nowrap;
		max-width: 100%;
		overflow: hidden;
		text-overflow: ellipsis;
	}
	.lab-s {
		display: inline-flex;
		white-space: nowrap;
		align-items: center;
		gap: 5px;
		font-size: 12px;
		line-height: 1.3;
		color: var(--muted-foreground);
	}
	.sdot {
		width: 6px;
		height: 6px;
		flex: none;
		border-radius: 50%;
		background: var(--success);
	}
	.lab.off .sdot {
		background: transparent;
		box-shadow: inset 0 0 0 1.5px var(--muted-foreground);
	}
	.lab.off .lab-n {
		color: var(--muted-foreground);
	}
	.lab.hot:not(:has([aria-disabled='true'])) .lab-btn {
		background: var(--primary-soft);
	}
	.route {
		position: absolute;
		inset: 0;
		width: 100%;
		height: 100%;
		pointer-events: none;
		overflow: visible;
	}
	.route line {
		stroke: var(--primary);
		stroke-width: 1.5;
		stroke-dasharray: 3 4;
		stroke-linecap: round;
	}
	.route.wait line {
		stroke: var(--muted-foreground);
		opacity: 0.7;
	}
	.pulse {
		position: absolute;
		left: -6px;
		top: -6px;
		width: 12px;
		height: 12px;
		border-radius: 50%;
		background: var(--primary);
		box-shadow: 0 0 0 4px color-mix(in srgb, var(--primary) 25%, transparent);
		pointer-events: none;
		transform: translate(var(--hx), var(--hy));
	}
	.pulse.go {
		animation: relay 1.8s infinite;
	}
	@keyframes relay {
		0% {
			transform: translate(var(--ax), var(--ay)) scale(0.6);
			opacity: 0;
			animation-timing-function: ease-out;
		}
		8% {
			transform: translate(var(--ax), var(--ay)) scale(1);
			opacity: 1;
			animation-timing-function: cubic-bezier(0.3, 0, 0.2, 1);
		}
		42% {
			transform: translate(var(--hx), var(--hy)) scale(1.4);
			opacity: 1;
			animation-timing-function: cubic-bezier(0.3, 0, 0.2, 1);
		}
		88% {
			transform: translate(var(--tx), var(--ty)) scale(1);
			opacity: 1;
		}
		100% {
			transform: translate(var(--tx), var(--ty)) scale(2);
			opacity: 0;
		}
	}
	@media (prefers-reduced-motion: reduce) {
		.plane,
		.orbit,
		.ctr,
		.mdl,
		.halo {
			transition: opacity 0.15s ease-out;
		}
		.led.busy,
		.pulse.go {
			animation: none;
		}
	}
</style>
