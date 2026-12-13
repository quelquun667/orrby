import { flushSync } from 'svelte';
import type {
	AdminStorage,
	OldStorage,
	StorageMove,
	StorageMoveCheck,
	StorageSide
} from '#lib/api/types.ts';

/** Test data of the storage move screens: plain facts, no assertion in it. */
const GB = 1024 ** 3;

export const LOCAL: StorageSide = { backend: 'local' };
export const S3: StorageSide = {
	backend: 's3',
	s3: {
		endpoint: 'https://s3.example.org',
		region: 'eu-west-3',
		bucket: 'orrby-files',
		prefix: 'orrby/',
		pathStyle: false
	}
};

export function move(over: Partial<StorageMove> = {}): StorageMove {
	return {
		id: 1,
		state: 'copying',
		source: LOCAL,
		target: S3,
		startedAt: '2026-12-13T10:00:00Z',
		totalObjects: 48213,
		totalBytes: 112 * GB,
		doneObjects: 12400,
		doneBytes: 31 * GB,
		bytesPerSec: 77 * 1024 ** 2,
		secondsLeft: 1080,
		reason: '',
		problems: 0,
		problemsAccepted: 0,
		...over
	};
}

export function old(over: Partial<OldStorage> = {}): OldStorage {
	return {
		side: LOCAL,
		objects: 48213,
		bytes: 112 * GB,
		keptSince: '2026-12-13T10:00:00Z',
		remind: false,
		erasedObjects: 0,
		...over
	};
}

export function check(over: Partial<StorageMoveCheck> = {}): StorageMoveCheck {
	return {
		refusal: '',
		findings: [],
		estimate: { objects: 48213, bytes: 112 * GB, bytesPerSec: 77 * 1024 ** 2, seconds: 1500 },
		...over
	};
}

export function storage(over: Partial<AdminStorage> = {}): AdminStorage {
	return {
		backend: 'local',
		mode: 'managed',
		state: 'ready',
		dataDir: '/var/lib/orrby',
		mounts: [],
		availableMounts: [],
		move: null,
		old: null,
		vault: {
			locked: false,
			reason: '',
			keyPath: '/var/lib/orrby/secret.key',
			secrets: [],
			fingerprint: 'fp-0-0'
		},
		...over
	};
}

/** Lets the promises and the effects run, a few turns. */
export async function settle() {
	for (let i = 0; i < 6; i++) {
		await Promise.resolve();
		flushSync();
		await new Promise((resolve) => setTimeout(resolve, 5));
	}
}

/** The button of the page with this name (the dialogs are in the document too). */
export function button(name: string): HTMLButtonElement | undefined {
	return [...document.querySelectorAll<HTMLButtonElement>('button')].find(
		(b) => b.textContent?.trim() === name
	);
}

export function click(element: Element | undefined | null) {
	if (!element) throw new Error('nothing to click');
	(element as HTMLElement).click();
	flushSync();
}
