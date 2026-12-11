import { flushSync, mount, unmount } from 'svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';
import type { FileEntry } from '#lib/files/model.ts';
import VersionsSection from './VersionsSection.svelte';

/* The file leaves while its versions load (the selection changed): nothing throws (#98 review, C10). */
const entry = {
	id: 'f1',
	spaceId: 1,
	parentId: null,
	mime: 'application/pdf',
	thumbnail: 'none',
	kind: 'pdf',
	name: 'report.pdf',
	bytes: 10,
	format: 'PDF',
	modifiedAt: new Date(0),
	createdAt: new Date(0)
} as FileEntry;

let mounted: object[] = [];
afterEach(() => {
	for (const component of mounted) void unmount(component);
	mounted = [];
	document.body.innerHTML = '';
});

describe('VersionsSection when its file is gone before the answer', () => {
	for (const outcome of ['answers', 'fails'] as const) {
		it(`reads no id of a missing file when the list ${outcome}`, async () => {
			const holder: { entry: FileEntry | null } = { entry };
			const rejections: unknown[] = [];
			const onRejection = (event: PromiseRejectionEvent) => rejections.push(event.reason);
			window.addEventListener('unhandledrejection', onRejection);
			let finish!: () => void;
			const api = {
				historyVersions: vi.fn(
					() =>
						new Promise<never>((resolve, reject) => {
							finish = () =>
								outcome === 'answers'
									? resolve({ floor: 0, versions: [] } as never)
									: reject(new Error('down'));
						})
				),
				restoreVersion: vi.fn(),
				restoreToDate: vi.fn(),
				historyVersionUrl: () => ''
			};
			mounted.push(
				mount(VersionsSection, {
					target: document.body,
					props: {
						get entry() {
							return holder.entry as FileEntry;
						},
						canRestore: true,
						api
					}
				})
			);
			flushSync();
			holder.entry = null;
			finish();
			await new Promise((resolve) => setTimeout(resolve, 20));
			window.removeEventListener('unhandledrejection', onRejection);
			expect(rejections).toEqual([]);
		});
	}
});
