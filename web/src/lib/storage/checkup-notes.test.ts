import { describe, expect, it } from 'vitest';
import { checkupText, KNOWN_REASONS } from './checkup.ts';

describe('server notes of phase 3 part B', () => {
	it('knows the certificate reason clock_behind and writes its date', () => {
		expect(KNOWN_REASONS['https.certificate']).toContain('clock_behind');
		const text = checkupText({
			id: 'https.certificate',
			status: 'unchecked',
			reason: 'clock_behind',
			params: { notBefore: '2026-11-15T10:00:00Z' }
		});
		expect(text.text).toMatch(/2026/);
		expect(text.text).not.toMatch(/undefined/);
		expect(text.todo).toBeTruthy();
	});

	it('shows the secret.key backup as a reminder under an ok line, not as a warning', () => {
		const withSecrets = checkupText({
			id: 'secrets.key',
			status: 'ok',
			reason: 'saved',
			params: { path: '/k', remind: 'backup' }
		});
		expect(withSecrets.reminder).toMatch(/secret\.key/);
		expect(withSecrets.todo).toBeNull();
		const empty = checkupText({ id: 'secrets.key', status: 'ok', reason: 'saved' });
		expect(empty.reminder).toBeNull();
		expect(KNOWN_REASONS['secrets.key']).not.toContain('backup');
	});

	it('writes the declared proxies in the sentence', () => {
		const text = checkupText({
			id: 'proxy.trusted',
			status: 'ok',
			reason: 'declared',
			params: { proxies: '10.0.0.0/8', count: 1 }
		});
		expect(text.text).toContain('10.0.0.0/8');
	});
});
