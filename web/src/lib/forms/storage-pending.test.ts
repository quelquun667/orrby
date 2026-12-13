import { describe, expect, it } from 'vitest';
import type { AdminStorage } from '#lib/api/types.ts';
import {
	canEnterKeys,
	countKeyChanges,
	emptyDraft,
	isEditingKeys,
	keysMissing,
	validateKeys
} from './storage-pending.ts';

function s3Storage(patch: Partial<AdminStorage> = {}, keys = { access: true, secret: true }) {
	const storage: AdminStorage = {
		backend: 's3',
		mode: 'managed',
		state: 'ready',
		dataDir: '/var/lib/orrby',
		s3: {
			endpoint: 'https://s3.example.org',
			region: 'eu-west-3',
			bucket: 'orrby-files',
			prefix: '',
			pathStyle: false,
			accessKeySet: keys.access,
			secretKeySet: keys.secret
		},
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
		...patch
	};
	return storage;
}

const local: AdminStorage = {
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
	}
};

describe('S3 keys draft', () => {
	it('starts empty, with nothing to save', () => {
		const storage = s3Storage();
		expect(countKeyChanges(storage, emptyDraft())).toBe(0);
		expect(isEditingKeys(storage, emptyDraft())).toBe(false);
	});

	it('opens the form on "Replace" and counts one change once something is typed', () => {
		const storage = s3Storage();
		const draft = { ...emptyDraft(), open: true };
		expect(isEditingKeys(storage, draft)).toBe(true);
		expect(countKeyChanges(storage, draft)).toBe(0);
		expect(countKeyChanges(storage, { ...draft, accessKey: 'AKIA' })).toBe(1);
		expect(countKeyChanges(storage, { ...draft, secretKey: 'x' })).toBe(1);
	});

	it('opens the form by itself when a key is not stored', () => {
		const storage = s3Storage({}, { access: true, secret: false });
		expect(keysMissing(storage)).toBe(true);
		expect(isEditingKeys(storage, emptyDraft())).toBe(true);
	});

	it('does not offer keys for a local storage or a locked vault', () => {
		expect(canEnterKeys(local)).toBe(false);
		expect(isEditingKeys(local, { ...emptyDraft(), open: true })).toBe(false);
		const locked = s3Storage({
			mounts: [],
			availableMounts: [],
			move: null,
			old: null,
			vault: {
				locked: true,
				reason: 'missing',
				keyPath: '/k',
				secrets: [],
				fingerprint: 'fp-0-0'
			}
		});
		expect(canEnterKeys(locked)).toBe(false);
		// What was typed before the vault locked is not a change that can be saved.
		expect(countKeyChanges(locked, { open: true, accessKey: 'a', secretKey: 'b' })).toBe(0);
	});

	it('refuses to save an empty or half-filled form: both keys are needed', () => {
		expect(validateKeys(emptyDraft())).toEqual({
			accessKey: 'required',
			secretKey: 'required'
		});
		expect(validateKeys({ open: true, accessKey: 'AKIA', secretKey: '' })).toEqual({
			secretKey: 'required'
		});
		expect(validateKeys({ open: true, accessKey: '  ', secretKey: 's' })).toEqual({
			accessKey: 'required'
		});
		expect(validateKeys({ open: true, accessKey: 'AKIA', secretKey: 's' })).toEqual({});
	});
});
