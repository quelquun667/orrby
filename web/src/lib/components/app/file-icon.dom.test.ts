import { flushSync, mount, unmount, type Component } from 'svelte';
import { afterEach, describe, expect, it } from 'vitest';
import BoxIcon from '@lucide/svelte/icons/box';
import FileArchiveIcon from '@lucide/svelte/icons/file-archive';
import FileCodeIcon from '@lucide/svelte/icons/file-code';
import FileSpreadsheetIcon from '@lucide/svelte/icons/file-spreadsheet';
import FileTextIcon from '@lucide/svelte/icons/file-text';
import FolderIcon from '@lucide/svelte/icons/folder';
import ImageIcon from '@lucide/svelte/icons/image';
import VideoIcon from '@lucide/svelte/icons/video';
import type { FileKind } from '#lib/files/model.ts';
import { cn } from '#lib/utils.ts';
import FileIcon, { ICON_NAME } from './FileIcon.svelte';

/*
 * FileIcon draws its <svg> from a string instead of Lucide's component (#199):
 * it must be the same drawing, with the same attributes, as Lucide's icon
 * drawn as FileIcon used to draw it (`strokeWidth={1.75}` and its class).
 */

const LUCIDE: Record<string, Component<Record<string, unknown>>> = {
	folder: FolderIcon,
	'file-text': FileTextIcon,
	image: ImageIcon,
	video: VideoIcon,
	'file-code': FileCodeIcon,
	'file-spreadsheet': FileSpreadsheetIcon,
	'file-archive': FileArchiveIcon,
	box: BoxIcon
};

let mounted: object[] = [];
afterEach(() => {
	for (const instance of mounted) unmount(instance);
	mounted = [];
	document.body.innerHTML = '';
});

function draw<P extends Record<string, unknown>>(component: Component<P>, props: P): SVGElement {
	const target = document.createElement('div');
	document.body.append(target);
	mounted.push(mount(component, { target, props }));
	flushSync();
	const svg = target.querySelector('svg');
	if (!svg) throw new Error('no svg');
	return svg;
}

/** The attributes of an element, with its class as a sorted set of names. */
function attrs(el: Element): Record<string, string> {
	const out: Record<string, string> = {};
	for (const a of Array.from(el.attributes)) {
		out[a.name] =
			a.name === 'class' ? a.value.split(/\s+/).filter(Boolean).sort().join(' ') : a.value;
	}
	return out;
}

function shape(svg: Element) {
	return {
		ns: svg.namespaceURI,
		attrs: attrs(svg),
		children: Array.from(svg.children).map((c) => ({
			tag: c.tagName,
			ns: c.namespaceURI,
			attrs: attrs(c)
		}))
	};
}

const KINDS = Object.keys(ICON_NAME) as FileKind[];

describe('FileIcon draws what Lucide draws', () => {
	it.each(KINDS)('%s, with the class of a row', (kind) => {
		const iconClass = 'size-5 md:size-[18px]';
		const ours = draw(FileIcon, { kind, class: 'size-10', iconClass });
		const lucide = draw(LUCIDE[ICON_NAME[kind]], {
			// As FileIcon drew it before: through cn, which merges the size classes.
			class: cn(
				'size-[18px]',
				kind === 'folder' && '[&_path]:fill-current [&_path]:[fill-opacity:0.25]',
				iconClass
			),
			strokeWidth: 1.75
		});
		expect(shape(ours)).toEqual(shape(lucide));
		expect(ours.children.length).toBeGreaterThan(0);
	});

	it('keeps the chip around the icon, hidden from screen readers', () => {
		const svg = draw(FileIcon, { kind: 'image', class: 'size-12' });
		const chip = svg.parentElement!;
		expect(chip.tagName).toBe('SPAN');
		expect(chip.getAttribute('aria-hidden')).toBe('true');
		expect(chip.className).toContain('size-12');
		expect(chip.className).toContain('bg-file-image-soft');
		expect(svg.getAttribute('class')).toContain('size-[18px]');
	});
});
