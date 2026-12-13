import { readFileSync } from 'node:fs';
import { describe, expect, it } from 'vitest';
import type { AdminStorage } from '#lib/api/types.ts';
import {
	confirmMatches,
	keyState,
	LOCK_REASONS,
	lockText,
	resetWord,
	secretLabel
} from './vault.ts';

function load(locale: string): Record<string, string> {
	const url = new URL(`../../../messages/${locale}.json`, import.meta.url);
	return JSON.parse(readFileSync(url, 'utf8')) as Record<string, string>;
}

describe('vault reasons', () => {
	for (const locale of ['en', 'fr']) {
		it(`${locale}: every lock reason says what happened and what to do`, () => {
			const messages = load(locale);
			for (const reason of LOCK_REASONS) {
				expect(messages, reason).toHaveProperty(`admin_vault_reason_${reason}`);
				expect(messages, reason).toHaveProperty(`admin_vault_reason_${reason}_todo`);
				expect(messages[`admin_vault_reason_${reason}`]).toContain('{path}');
			}
		});

		it(`${locale}: the stored secrets have a readable name`, () => {
			const messages = load(locale);
			expect(messages).toHaveProperty('admin_vault_secret_s3_default_access_key');
			expect(messages).toHaveProperty('admin_vault_secret_s3_default_secret_key');
		});
	}

	it('puts the key path in the text', () => {
		expect(lockText('missing', '/var/lib/orrby/secret.key').text).toContain(
			'/var/lib/orrby/secret.key'
		);
	});

	it('does not fail on a reason it does not know', () => {
		const odd = lockText('from_the_future' as never, '/k');
		expect(odd.text).toBeTruthy();
		expect(odd.todo).toBeTruthy();
	});

	it('names the two-step sign-in key of an account, by name when it is known', () => {
		const names = new Map([[3, 'Alex']]);
		expect(secretLabel('user.3.totp.key', names)).toContain('Alex');
		expect(secretLabel('user.3.totp.key', names)).not.toContain('user.3');
		const anon = secretLabel('user.9.totp.key', names);
		expect(anon).not.toContain('user.9');
		expect(anon).not.toContain('Alex');
		expect(secretLabel('user.3.totp.key')).toBe(anon);
	});

	for (const locale of ['en', 'fr']) {
		it(`${locale}: the reset says what happens to two-step sign-in`, () => {
			const messages = load(locale);
			expect(messages).toHaveProperty('admin_vault_secret_totp_named');
			expect(messages).toHaveProperty('admin_vault_secret_totp_anon');
			expect(messages.admin_vault_secret_totp_named).toContain('{name}');
			expect(messages.admin_vault_reset_after).toMatch(/recovery|secours/);
		});
	}

	it('names a secret in words, or keeps its technical name', () => {
		expect(secretLabel('s3.default.access_key')).not.toBe('s3.default.access_key');
		expect(secretLabel('oidc.client_secret')).toBe('oidc.client_secret');
	});
});

describe('reset confirmation word', () => {
	it('needs the word, not an empty field', () => {
		expect(confirmMatches('')).toBe(false);
		expect(confirmMatches('   ')).toBe(false);
		expect(confirmMatches('oui')).toBe(false);
	});

	it('accepts the word whatever its case, accents and spaces', () => {
		const word = resetWord();
		expect(confirmMatches(word)).toBe(true);
		expect(confirmMatches(` ${word.toLowerCase()} `)).toBe(true);
		expect(confirmMatches(word.normalize('NFD').replace(/\p{M}/gu, ''))).toBe(true);
	});

	it('refuses a part of the word', () => {
		expect(confirmMatches(resetWord().slice(0, -1))).toBe(false);
	});
});

describe('keyState', () => {
	const s3 = {
		endpoint: 'https://s3.example.org',
		region: 'eu-west-3',
		bucket: 'b',
		prefix: '',
		pathStyle: false
	};
	const secrets = [
		{ name: 's3.default.access_key', updatedAt: '2026-11-15T10:00:00Z' },
		{ name: 's3.default.secret_key', updatedAt: '2026-11-15T10:00:00Z' }
	];
	const storage = (set: boolean, locked: boolean): AdminStorage => ({
		backend: 's3',
		mode: 'managed',
		state: locked ? 'vault_locked' : 'ready',
		dataDir: '/data',
		s3: { ...s3, accessKeySet: set, secretKeySet: set },
		mounts: [],
		availableMounts: [],
		move: null,
		old: null,
		vault: {
			locked,
			reason: locked ? 'missing' : '',
			keyPath: '/data/secret.key',
			secrets,
			fingerprint: 'fp'
		}
	});

	it('says a stored key is set', () => {
		expect(keyState(storage(true, false), 'accessKey')).toBe('set');
	});

	it('says a key the locked vault lists is saved but unreadable, not missing', () => {
		expect(keyState(storage(false, true), 'accessKey')).toBe('unreadable');
		expect(keyState(storage(false, true), 'secretKey')).toBe('unreadable');
	});

	it('says a key is missing when nothing lists it', () => {
		const empty = storage(false, false);
		empty.vault.secrets = [];
		expect(keyState(empty, 'accessKey')).toBe('unset');
		const lockedEmpty = storage(false, true);
		lockedEmpty.vault.secrets = [];
		expect(keyState(lockedEmpty, 'secretKey')).toBe('unset');
	});
});
