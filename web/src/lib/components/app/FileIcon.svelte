<script module lang="ts">
	import type { FileKind } from '#lib/files/model.ts';

	/*
	 * The drawings of Lucide's folder, file-text, image, video, file-code,
	 * file-spreadsheet, file-archive and box icons (@lucide/svelte). Every row of a
	 * list has one: Lucide's component builds its attributes and each shape at
	 * run time, which was most of the time spent drawing a row (#199). Here the
	 * <svg> is a string made once per kind and class. file-icon.dom.test.ts
	 * checks it against Lucide's own icons, so an upgrade that changes a drawing
	 * fails there.
	 */
	type Shape = [tag: 'path' | 'rect' | 'circle', attrs: Record<string, string>];
	const PAGE =
		'M6 22a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2h8a2.4 2.4 0 0 1 1.704.706l3.588 3.588A2.4 2.4 0 0 1 20 8v12a2 2 0 0 1-2 2z';
	const FOLD = 'M14 2v5a1 1 0 0 0 1 1h5';
	const path = (d: string): Shape => ['path', { d }];
	export const SHAPES: Record<string, Shape[]> = {
		folder: [
			path(
				'M20 20a2 2 0 0 0 2-2V8a2 2 0 0 0-2-2h-7.9a2 2 0 0 1-1.69-.9L9.6 3.9A2 2 0 0 0 7.93 3H4a2 2 0 0 0-2 2v13a2 2 0 0 0 2 2Z'
			)
		],
		'file-text': [path(PAGE), path(FOLD), path('M10 9H8'), path('M16 13H8'), path('M16 17H8')],
		image: [
			['rect', { width: '18', height: '18', x: '3', y: '3', rx: '2', ry: '2' }],
			['circle', { cx: '9', cy: '9', r: '2' }],
			path('m21 15-3.086-3.086a2 2 0 0 0-2.828 0L6 21')
		],
		video: [
			path('m16 13 5.223 3.482a.5.5 0 0 0 .777-.416V7.87a.5.5 0 0 0-.752-.432L16 10.5'),
			['rect', { x: '2', y: '6', width: '14', height: '12', rx: '2' }]
		],
		'file-code': [
			path(PAGE),
			path(FOLD),
			path('M10 12.5 8 15l2 2.5'),
			path('m14 12.5 2 2.5-2 2.5')
		],
		'file-spreadsheet': [
			path(PAGE),
			path(FOLD),
			path('M8 13h2'),
			path('M14 13h2'),
			path('M8 17h2'),
			path('M14 17h2')
		],
		'file-archive': [
			path(
				'M13.659 22H18a2 2 0 0 0 2-2V8a2.4 2.4 0 0 0-.706-1.706l-3.588-3.588A2.4 2.4 0 0 0 14 2H6a2 2 0 0 0-2 2v11.5'
			),
			path(FOLD),
			path('M8 12v-1'),
			path('M8 18v-2'),
			path('M8 7V6'),
			['circle', { cx: '8', cy: '20', r: '2' }]
		],
		box: [
			path(
				'M21 8a2 2 0 0 0-1-1.73l-7-4a2 2 0 0 0-2 0l-7 4A2 2 0 0 0 3 8v8a2 2 0 0 0 1 1.73l7 4a2 2 0 0 0 2 0l7-4A2 2 0 0 0 21 16Z'
			),
			path('m3.3 7 8.7 5 8.7-5'),
			path('M12 22V12')
		]
	};

	/** The Lucide icon of each kind. */
	export const ICON_NAME: Record<FileKind, string> = {
		folder: 'folder',
		pdf: 'file-text',
		doc: 'file-text',
		image: 'image',
		video: 'video',
		code: 'file-code',
		sheet: 'file-spreadsheet',
		archive: 'file-archive',
		model: 'box'
	};

	const escape = (value: string): string =>
		value.replaceAll('&', '&amp;').replaceAll('"', '&quot;').replaceAll('<', '&lt;');

	/** A cache of strings that never change, not state: nothing reads it reactively. */
	// eslint-disable-next-line svelte/prefer-svelte-reactivity
	const made = new Map<string, string>();

	/** The <svg> of an icon, as Lucide draws it with `strokeWidth={1.75}` and `class`. */
	export function iconMarkup(name: string, className: string): string {
		const key = `${name}\n${className}`;
		let svg = made.get(key);
		if (svg === undefined) {
			const shapes = SHAPES[name]
				.map(
					([tag, attrs]) =>
						`<${tag} ${Object.entries(attrs)
							.map(([k, v]) => `${k}="${escape(v)}"`)
							.join(' ')}></${tag}>`
				)
				.join('');
			svg =
				`<svg xmlns="http://www.w3.org/2000/svg" width="24" height="24" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75" stroke-linecap="round" stroke-linejoin="round" ` +
				`class="${escape(`lucide lucide-${name} lucide-icon ${className}`.trim())}" aria-hidden="true">${shapes}</svg>`;
			made.set(key, svg);
		}
		return svg;
	}
</script>

<script lang="ts">
	import { cn } from '#lib/utils.ts';

	/*
	 * The type of a file: its icon on a tinted chip. Folders take the brand
	 * colour, every other type its own file-* token.
	 */
	const CHIP: Record<FileKind, string> = {
		folder: 'bg-primary-soft text-primary-ink',
		pdf: 'bg-file-pdf-soft text-file-pdf',
		doc: 'bg-file-doc-soft text-file-doc',
		image: 'bg-file-image-soft text-file-image',
		video: 'bg-file-video-soft text-file-video',
		code: 'bg-file-code-soft text-file-code',
		sheet: 'bg-file-sheet-soft text-file-sheet',
		archive: 'bg-file-archive-soft text-file-archive',
		model: 'bg-file-code-soft text-file-code'
	};

	let {
		kind,
		class: className,
		iconClass
	}: { kind: FileKind; class?: string; iconClass?: string } = $props();

	const svg = $derived(
		iconMarkup(
			ICON_NAME[kind],
			cn(
				'size-[18px]',
				kind === 'folder' && '[&_path]:fill-current [&_path]:[fill-opacity:0.25]',
				iconClass
			)
		)
	);
</script>

<span
	aria-hidden="true"
	class={cn('grid shrink-0 place-items-center rounded-md', CHIP[kind], className)}
>
	<!-- Static markup made above from fixed drawings and the classes of the callers, never from data. -->
	<!-- eslint-disable-next-line svelte/no-at-html-tags -->
	{@html svg}
</span>
