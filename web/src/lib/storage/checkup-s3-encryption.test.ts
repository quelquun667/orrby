import { describe, expect, it } from 'vitest';
import type { CheckFinding } from '#lib/api/types.ts';
import * as m from '#lib/paraglide/messages.js';
import { checkupText, KNOWN_REASONS } from './checkup.ts';

/*
 * The two lines the checkup gains with the encryption of the files (1.12.0):
 * each reason it can give has its sentence, and what to do for a warning.
 */
const line = (
	id: CheckFinding['id'],
	status: CheckFinding['status'],
	reason?: string
): CheckFinding => ({
	id,
	status,
	...(reason ? { reason } : {})
});

describe('s3.encryption', () => {
	it('says the prepared-but-not-started case, with what to do', () => {
		const words = checkupText(line('s3.encryption', 'warning', 'pending'));
		expect(words.title).toBe(m.checkup_s3_encryption_title());
		expect(words.text).toBe(m.checkup_s3_encryption_pending());
		expect(words.todo).toBe(m.checkup_s3_encryption_pending_todo());
	});

	it.each(KNOWN_REASONS['s3.encryption'].filter((r) => r !== 'ok'))(
		'has a sentence for %s',
		(reason) => {
			const words = checkupText(line('s3.encryption', 'warning', reason));
			expect(words.text).not.toContain('Unknown finding');
			expect(words.text.length).toBeGreaterThan(0);
		}
	);

	it('says what to do for the off line, which is no warning', () => {
		const words = checkupText(line('s3.encryption', 'ok', 'off'));
		expect(words.text).toBe(m.checkup_s3_encryption_off());
	});

	it('says ok when the files are encrypted', () => {
		expect(checkupText(line('s3.encryption', 'ok')).text).toBe(m.checkup_s3_encryption_ok());
	});
});

describe('s3.versions', () => {
	it('says the copies in the clear that may stay at the provider, with what to do', () => {
		const words = checkupText(line('s3.versions', 'warning', 'kept'));
		expect(words.text).toBe(m.checkup_s3_versions_kept());
		expect(words.todo).toBe(m.checkup_s3_versions_kept_todo());
	});

	it('says ok without encryption, and nothing known with it', () => {
		expect(checkupText(line('s3.versions', 'ok')).text).toBe(m.checkup_s3_versions_ok());
	});
});
