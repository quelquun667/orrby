import { flushSync, mount, unmount } from 'svelte';
import { toast } from 'svelte-sonner';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { AdminUpdates } from '#lib/api/types.ts';
import * as m from '#lib/paraglide/messages.js';
import UpdatesSection from './UpdatesSection.svelte';

/*
 * Administration > About, "Updates", on a page served over plain HTTP: there
 * is no navigator.clipboard, and the Copy buttons still copy and say so.
 */
vi.mock('svelte-sonner', () => ({ toast: { success: vi.fn(), error: vi.fn() } }));

const available: AdminUpdates = {
	enabled: true,
	checking: false,
	state: 'available',
	current: '1.1.0',
	latest: '1.2.0',
	releaseUrl: 'https://github.com/quelquun667/orrby/releases/tag/v1.2.0',
	checkedAt: null,
	attemptAt: null,
	error: '',
	errorStatus: 0,
	install: 'docker',
	arch: ''
};

let component: object | undefined;
let copied: string[];

beforeEach(() => {
	copied = [];
	vi.mocked(toast.success).mockClear();
	vi.mocked(toast.error).mockClear();
	Object.defineProperty(navigator, 'clipboard', { value: undefined, configurable: true });
	Object.defineProperty(document, 'execCommand', {
		value: vi.fn(() => {
			const area = document.activeElement as HTMLTextAreaElement;
			copied.push(area.value);
			return true;
		}),
		configurable: true
	});
	component = mount(UpdatesSection, {
		target: document.body,
		props: { updates: available, onexpired: vi.fn() }
	});
	flushSync();
});

afterEach(() => {
	if (component) void unmount(component);
	document.body.innerHTML = '';
	Reflect.deleteProperty(document, 'execCommand');
	vi.restoreAllMocks();
});

describe('Copy on plain HTTP', () => {
	it('copies the update command and shows the success, not the failure', async () => {
		const button = document.querySelector<HTMLButtonElement>(
			'[data-command="docker-pull"] button'
		)!;
		button.click();
		await vi.waitFor(() => expect(toast.success).toHaveBeenCalledWith(m.addons_tools_copied()));
		expect(copied).toEqual(['docker compose pull\ndocker compose up -d']);
		expect(toast.error).not.toHaveBeenCalled();
	});

	it('still tells the failure when nothing can copy', async () => {
		vi.mocked(document.execCommand).mockReturnValue(false);
		document.querySelector<HTMLButtonElement>('[data-command="docker-pull"] button')!.click();
		await vi.waitFor(() =>
			expect(toast.error).toHaveBeenCalledWith(m.addons_tools_copy_failed())
		);
		expect(toast.success).not.toHaveBeenCalled();
	});
});
