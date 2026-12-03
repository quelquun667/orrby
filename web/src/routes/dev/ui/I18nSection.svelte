<script lang="ts">
	import { formatBytes, formatExactDate, formatRelativeTime } from '#lib/i18n/format.ts';
	import { LOCALE_NAMES, getLocale, locales, setLocale } from '#lib/i18n/locale.ts';
	import * as m from '#lib/paraglide/messages.js';

	// Messages and formats in the current language. Switching reloads the page,
	// as Paraglide does by default.

	const locale = getLocale();
	const now = new Date();
	const ago = (minutes: number) => new Date(now.getTime() - minutes * 60_000);

	const COUNTS = [0, 1, 2, 7000, 1_000_000];
	const SIZES = [0, 1023, 1536, 2.4 * 1024 ** 2, 12.4 * 1024 ** 3, 2 * 1024 ** 4];
	const DATES = [ago(0.5), ago(5), ago(120), ago(60 * 24), ago(60 * 24 * 3), ago(60 * 24 * 40)];
	const ACTIONS = [
		m.action_upload(),
		m.action_new_folder(),
		m.action_download(),
		m.action_rename(),
		m.action_trash(),
		m.action_undo()
	];
</script>

<section class="rounded-xl bg-card p-6" aria-labelledby="i18n">
	<div class="flex flex-wrap items-center justify-between gap-4">
		<h2 id="i18n" class="text-lg font-semibold">Language and formats</h2>
		<div
			role="radiogroup"
			aria-label={m.language_label()}
			class="inline-flex rounded-md bg-secondary p-1"
		>
			{#each locales as option (option)}
				<button
					type="button"
					role="radio"
					lang={option}
					aria-checked={locale === option}
					class="h-8 rounded-sm px-3 text-sm font-semibold text-muted-foreground transition-colors hover:text-foreground aria-checked:bg-card aria-checked:text-primary-ink"
					onclick={() => setLocale(option)}
				>
					{LOCALE_NAMES[option]}
				</button>
			{/each}
		</div>
	</div>
	<p class="mt-1 text-sm text-muted-foreground">
		Messages live in <code class="font-mono">web/messages/&lbrace;en,fr&rbrace;.json</code>; a
		test keeps both files in step. Sizes count in powers of 1024.
	</p>
	<div class="mt-5 grid gap-6 sm:grid-cols-2 lg:grid-cols-4">
		<div>
			<h3 class="text-sm font-semibold text-muted-foreground">Actions</h3>
			<ul class="mt-2 flex flex-col gap-1">
				{#each ACTIONS as action (action)}
					<li>{action}</li>
				{/each}
			</ul>
		</div>
		<div>
			<h3 class="text-sm font-semibold text-muted-foreground">Plurals</h3>
			<ul class="mt-2 flex flex-col gap-1 tabular-nums">
				{#each COUNTS as count (count)}
					<li>{m.files_count({ count })}</li>
				{/each}
			</ul>
		</div>
		<div>
			<h3 class="text-sm font-semibold text-muted-foreground">Sizes</h3>
			<ul class="mt-2 flex flex-col gap-1 tabular-nums">
				{#each SIZES as size (size)}
					<li>{formatBytes(size, locale)}</li>
				{/each}
			</ul>
		</div>
		<div>
			<h3 class="text-sm font-semibold text-muted-foreground">Dates</h3>
			<ul class="mt-2 flex flex-col gap-1">
				{#each DATES as date (date.getTime())}
					<li title={formatExactDate(date, locale)}>
						{formatRelativeTime(date, now, locale)}
					</li>
				{/each}
			</ul>
		</div>
	</div>
</section>
