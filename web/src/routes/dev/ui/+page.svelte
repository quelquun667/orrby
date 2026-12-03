<script lang="ts">
	import { THEME_PREFERENCES, type ThemePreference } from '#lib/theme/theme.ts';
	import { theme } from '#lib/theme/theme.svelte.ts';
	import Components from './Components.svelte';
	import I18nSection from './I18nSection.svelte';

	// Development reference: the tokens of src/lib/styles/tokens.css as they
	// render in the current theme. Components follow the tokens.

	const THEME_LABELS: Record<ThemePreference, string> = {
		light: 'Light',
		dark: 'Dark',
		system: 'System'
	};

	const COLOR_GROUPS: { title: string; tokens: string[] }[] = [
		{ title: 'Surfaces', tokens: ['background', 'card', 'popover', 'muted', 'accent'] },
		{ title: 'Text', tokens: ['foreground', 'muted-foreground'] },
		{
			title: 'Brand',
			tokens: ['primary', 'primary-soft', 'primary-ink', 'primary-foreground']
		},
		{
			title: 'Status',
			tokens: [
				'destructive',
				'destructive-soft',
				'success',
				'success-soft',
				'warning',
				'warning-soft'
			]
		},
		{ title: 'Lines', tokens: ['border', 'border-strong', 'input', 'ring'] }
	];

	const FILE_TYPES: { token: string; label: string }[] = [
		{ token: 'pdf', label: 'PDF' },
		{ token: 'doc', label: 'DOC' },
		{ token: 'image', label: 'JPG' },
		{ token: 'video', label: 'MP4' },
		{ token: 'code', label: 'TS' },
		{ token: 'sheet', label: 'XLS' },
		{ token: 'archive', label: 'ZIP' }
	];

	const TYPE_SCALE: { cls: string; size: string; use: string; sample: string }[] = [
		{
			cls: 'text-4xl font-bold tracking-tight',
			size: '48',
			use: 'Big figures',
			sample: '12,4 Go'
		},
		{
			cls: 'text-3xl font-bold tracking-tight',
			size: '32',
			use: 'Empty states',
			sample: 'Nothing here yet'
		},
		{
			cls: 'text-2xl font-bold tracking-tight',
			size: '24',
			use: 'Dialog titles',
			sample: 'Move 3 items'
		},
		{
			cls: 'text-xl font-bold tracking-tight',
			size: '20',
			use: 'Page titles',
			sample: 'Projets'
		},
		{ cls: 'text-lg font-semibold', size: '16', use: 'Section titles', sample: 'Recent files' },
		{
			cls: 'text-base font-semibold',
			size: '14',
			use: 'File names',
			sample: 'plan-maison.pdf'
		},
		{
			cls: 'text-base',
			size: '14',
			use: 'Body text',
			sample: 'Drop files here to upload them.'
		},
		{
			cls: 'text-sm text-muted-foreground tabular-nums',
			size: '13',
			use: 'Secondary',
			sample: '2,4 Mo, 2 hours ago'
		},
		{
			cls: 'text-xs text-muted-foreground',
			size: '12',
			use: 'Captions',
			sample: 'Purged in 30 days'
		}
	];

	const RADII: { cls: string; size: string; use: string }[] = [
		{ cls: 'rounded-md', size: '6 px', use: 'Buttons, inputs' },
		{ cls: 'rounded-lg', size: '10 px', use: 'Cards, dialogs, panels' },
		{ cls: 'rounded-xl', size: '14 px', use: 'Main content sheet' }
	];

	const MOTION: { name: string; duration: string; easing: string }[] = [
		{
			name: 'Fast, ease-out (hover, press)',
			duration: '--duration-fast',
			easing: '--easing-out'
		},
		{
			name: 'Base, ease-out (most transitions)',
			duration: '--duration-base',
			easing: '--easing-out'
		},
		{
			name: 'Slow, spring (menus, dialogs, toasts)',
			duration: '--duration-slow',
			easing: '--easing-spring'
		}
	];

	let values = $state<Record<string, string>>({});
	let moved = $state(false);

	// Read the computed values after the theme class has been applied.
	$effect(() => {
		void theme.resolved;
		const frame = requestAnimationFrame(() => {
			const style = getComputedStyle(document.documentElement);
			const next: Record<string, string> = {};
			for (const name of COLOR_GROUPS.flatMap((g) => g.tokens)) {
				next[name] = style.getPropertyValue(`--${name}`).trim();
			}
			for (const name of ['duration-fast', 'duration-base', 'duration-slow']) {
				next[name] = style.getPropertyValue(`--${name}`).trim();
			}
			values = next;
		});
		return () => cancelAnimationFrame(frame);
	});
</script>

<svelte:head>
	<title>UI reference, Orrby</title>
</svelte:head>

<div class="mx-auto max-w-5xl px-4 py-8 sm:px-8">
	<header class="flex flex-wrap items-end justify-between gap-4">
		<div>
			<h1 class="text-xl font-bold tracking-tight">UI reference</h1>
			<p class="mt-1 text-sm text-muted-foreground">
				Tokens and components as they render in the current theme. Development builds only.
			</p>
		</div>
		<div
			role="radiogroup"
			aria-label="Theme"
			class="inline-flex rounded-md bg-card p-1 shadow-raised"
		>
			{#each THEME_PREFERENCES as preference (preference)}
				<button
					type="button"
					role="radio"
					aria-checked={theme.preference === preference}
					class="h-8 rounded-sm px-3 text-sm font-semibold text-muted-foreground transition-colors hover:text-foreground aria-checked:bg-primary-soft aria-checked:text-primary-ink"
					onclick={() => theme.set(preference)}
				>
					{THEME_LABELS[preference]}
				</button>
			{/each}
		</div>
	</header>

	<main class="mt-6 flex flex-col gap-6">
		<I18nSection />

		<section class="rounded-xl bg-card p-6" aria-labelledby="colors">
			<h2 id="colors" class="text-lg font-semibold">Colours</h2>
			<p class="mt-1 text-sm text-muted-foreground">
				One brand colour; red only for destructive actions. Every text pair is checked for
				4.5:1 in both themes by <code class="font-mono">tokens.test.ts</code>.
			</p>
			<div class="mt-5 grid gap-6 sm:grid-cols-2 lg:grid-cols-3">
				{#each COLOR_GROUPS as group (group.title)}
					<div>
						<h3 class="text-sm font-semibold text-muted-foreground">{group.title}</h3>
						<ul class="mt-2 flex flex-col gap-2">
							{#each group.tokens as token (token)}
								<li class="flex items-center gap-3">
									<span
										class="size-9 flex-none rounded-md border border-border"
										style:background-color="var(--{token})"
									></span>
									<span class="min-w-0">
										<span class="block truncate font-mono text-sm">
											{token}
										</span>
										<span class="block font-mono text-xs text-muted-foreground">
											{values[token] ?? ''}
										</span>
									</span>
								</li>
							{/each}
						</ul>
					</div>
				{/each}
				<div>
					<h3 class="text-sm font-semibold text-muted-foreground">File types</h3>
					<ul class="mt-2 grid grid-cols-4 gap-2">
						{#each FILE_TYPES as file (file.token)}
							<li
								class="grid h-11 place-items-center rounded-md text-xs font-bold"
								style:background-color="var(--file-{file.token}-soft)"
								style:color="var(--file-{file.token})"
							>
								{file.label}
							</li>
						{/each}
					</ul>
				</div>
			</div>
		</section>

		<section class="rounded-xl bg-card p-6" aria-labelledby="type">
			<h2 id="type" class="text-lg font-semibold">Typography</h2>
			<p class="mt-1 text-sm text-muted-foreground">
				Figtree, self-hosted. Sizes and dates use tabular figures; the system monospace is
				for code and hashes only.
			</p>
			<dl class="mt-5 flex flex-col divide-y divide-border">
				{#each TYPE_SCALE as row (row.use)}
					<div class="grid grid-cols-[9.5rem_1fr] items-baseline gap-4 py-3">
						<dt class="text-sm text-muted-foreground">
							<span class="tabular-nums">{row.size}</span> px, {row.use.toLowerCase()}
						</dt>
						<dd class="{row.cls} min-w-0 truncate">{row.sample}</dd>
					</div>
				{/each}
				<div class="grid grid-cols-[9.5rem_1fr] items-baseline gap-4 py-3">
					<dt class="text-sm text-muted-foreground">Mono</dt>
					<dd class="min-w-0 truncate font-mono text-sm">sha256 9f2c 41d0 e7a3</dd>
				</div>
			</dl>
		</section>

		<div class="grid gap-6 md:grid-cols-2">
			<section class="rounded-xl bg-card p-6" aria-labelledby="shape">
				<h2 id="shape" class="text-lg font-semibold">Radius and depth</h2>
				<ul class="mt-5 flex flex-col gap-4">
					{#each RADII as radius (radius.cls)}
						<li class="flex items-center gap-4">
							<span class="size-12 flex-none border-2 border-primary {radius.cls}"
							></span>
							<span>
								<span class="block font-semibold">{radius.size}</span>
								<span class="block text-sm text-muted-foreground">
									{radius.use}
								</span>
							</span>
						</li>
					{/each}
				</ul>
				<div class="mt-6 grid grid-cols-2 gap-4">
					<div class="rounded-lg bg-card p-4 text-sm shadow-raised ring-1 ring-border">
						Raised
					</div>
					<div class="rounded-lg bg-popover p-4 text-sm shadow-overlay">Overlay</div>
				</div>
			</section>

			<section class="rounded-xl bg-card p-6" aria-labelledby="motion">
				<div class="flex items-center justify-between gap-4">
					<h2 id="motion" class="text-lg font-semibold">Motion</h2>
					<button
						type="button"
						class="h-9 rounded-md bg-primary px-4 text-sm font-semibold text-primary-foreground transition-transform duration-[var(--duration-fast)] hover:bg-primary/90 active:scale-96"
						onclick={() => (moved = !moved)}
					>
						Play
					</button>
				</div>
				<p class="mt-1 text-sm text-muted-foreground">
					Transform and opacity only. With reduced motion, things fade instead of moving.
				</p>
				<ul class="mt-5 flex flex-col gap-4">
					{#each MOTION as item (item.name)}
						<li>
							<p class="text-sm">
								{item.name}
								<span class="text-muted-foreground tabular-nums">
									{values[item.duration.slice(2)] ?? ''}
								</span>
							</p>
							<div class="mt-2 rounded-md bg-muted p-1">
								<div class="@container">
									<span
										class={[
											'block size-6 rounded-sm bg-primary motion-safe:transition-transform motion-reduce:transition-opacity',
											moved &&
												'motion-safe:translate-x-[calc(100cqw-1.5rem)] motion-reduce:opacity-40'
										]}
										style:transition-duration="var({item.duration})"
										style:transition-timing-function="var({item.easing})"
									></span>
								</div>
							</div>
						</li>
					{/each}
				</ul>
			</section>
		</div>

		<Components />
	</main>
</div>
