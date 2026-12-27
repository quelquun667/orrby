import { mkdirSync, readFileSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { expect } from 'vitest';

/*
 * The payloads the web sends for a series a device wrote on UTC's clock
 * (#135) are kept in `internal/addons/<addon>/testdata/webutc/<case>.json`,
 * and the Go tests of each addon send them to the real route. The web tests
 * check that what the forms send is what those files say; with
 * ORRBY_WRITE_CONTRACT=1 they write the files instead.
 */
export function contract(addon: 'calendar' | 'reminders', name: string, payload: unknown): void {
	// The tests run from web/.
	const dir = join(process.cwd(), '..', 'internal', 'addons', addon, 'testdata', 'webutc');
	const file = join(dir, `${name}.json`);
	const text = `${JSON.stringify(payload, null, '\t')}\n`;
	if (process.env.ORRBY_WRITE_CONTRACT === '1') {
		mkdirSync(dir, { recursive: true });
		writeFileSync(file, text);
		return;
	}
	expect(JSON.parse(readFileSync(file, 'utf8'))).toEqual(JSON.parse(text));
}
