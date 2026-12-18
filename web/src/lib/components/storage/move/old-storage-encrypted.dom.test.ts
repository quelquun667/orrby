import { mount, unmount } from 'svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';
import * as m from '#lib/paraglide/messages.js';
import { S3, move, old } from './move-fixtures.ts';
import OldStorageCard from './OldStorageCard.svelte';

/*
 * The card of the old storage (V2): while the files are encrypted, an old S3
 * bucket keeps copies in the clear, and the card says so; off, or an old
 * storage on the disk, it does not.
 */
let instance: object | null = null;
afterEach(() => {
	if (instance) void unmount(instance);
	instance = null;
	document.body.innerHTML = '';
});

function show(side: typeof S3, encryption?: 'off' | 'encrypting' | 'on' | 'decrypting') {
	instance = mount(OldStorageCard, {
		target: document.body,
		props: {
			old: old({ side }),
			move: move({ state: 'switched' }),
			encryption,
			onerase: vi.fn(),
			onforget: vi.fn(),
			onremind: vi.fn()
		}
	});
}
const sentence = () =>
	document.querySelector('[data-testid="old-storage-plain"]')?.textContent?.trim();

describe('the old storage and the encryption', () => {
	it.each(['on', 'encrypting', 'decrypting'] as const)(
		'says the copies in the clear while %s',
		(state) => {
			show(S3, state);
			expect(sentence()).toBe(m.crypt_warn_old_storage({ bucket: 'orrby-files' }));
		}
	);

	it('says nothing when the encryption is off, or unknown', () => {
		show(S3, 'off');
		expect(sentence()).toBeUndefined();
		document.body.innerHTML = '';
		show(S3, undefined);
		expect(sentence()).toBeUndefined();
	});

	it('says nothing for an old storage on the local disk', () => {
		show({ backend: 'local' }, 'on');
		expect(sentence()).toBeUndefined();
	});
});
