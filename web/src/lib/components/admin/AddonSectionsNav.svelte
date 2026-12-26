<script lang="ts" module>
	/**
	 * Scrolls to the section with this anchor and puts the focus on its title,
	 * so the keyboard goes on from there. False when the page has no such
	 * section (yet).
	 */
	export function goToSection(id: string): boolean {
		const section = document.getElementById(id);
		if (!section) return false;
		const title = section.querySelector<HTMLElement>('h2, h3, h4') ?? section;
		if (!title.hasAttribute('tabindex')) title.setAttribute('tabindex', '-1');
		// A title the page focuses draws no ring, as on the other pages: it is not a control.
		title.classList.add('outline-none');
		const still = window.matchMedia?.('(prefers-reduced-motion: reduce)').matches ?? false;
		title.scrollIntoView?.({ block: 'start', behavior: still ? 'auto' : 'smooth' });
		title.focus({ preventScroll: true });
		return true;
	}
</script>

<script lang="ts">
	import { SECTION_KEY, type SectionId } from '#lib/addons/sections.ts';
	import { textOf } from '#lib/addons/text.ts';
	import * as m from '#lib/paraglide/messages.js';

	/*
	 * The shortcuts above the sections of a component's page: one link per
	 * section the page shows (`sectionsOf`), to its anchor. A click scrolls to
	 * the section and puts the focus on its title, so the keyboard goes on
	 * from there; the address does not change (the router would count it as
	 * a navigation).
	 */
	let {
		sections,
		labels = {}
	}: {
		sections: readonly SectionId[];
		/** Another title for a section (the "Remove" section of a removed component erases its data). */
		labels?: Partial<Record<SectionId, string>>;
	} = $props();

	function go(event: MouseEvent, id: SectionId) {
		if (goToSection(id)) event.preventDefault();
	}
</script>

<nav aria-label={m.addon_page_sections()} class="mt-5" data-sections-nav>
	<ul class="flex flex-wrap gap-2">
		{#each sections as id (id)}
			<li>
				<a
					href="#{id}"
					data-section-link={id}
					class="inline-flex h-8 items-center rounded-full bg-secondary px-3 text-sm font-medium hover:bg-accent"
					onclick={(event) => go(event, id)}
				>
					{labels[id] ?? textOf(SECTION_KEY[id], id)}
				</a>
			</li>
		{/each}
	</ul>
</nav>
