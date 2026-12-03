import { readFileSync } from 'node:fs';
import { describe, expect, it } from 'vitest';

/*
 * The toast stack is not needed for the first screen: the root layout loads
 * it with Deferred once the page is drawn, so svelte-sonner's components stay
 * out of the JavaScript of the opening (PLAN 9.2, `npm run budget`). A static
 * import of it in the root layout puts it back before the first screen.
 */
const layout = readFileSync(new URL('../../../routes/+layout.svelte', import.meta.url), 'utf8');
const script = layout.slice(layout.indexOf('<script'), layout.indexOf('</script>'));

describe('the toast stack at the opening of the app', () => {
	it('is not imported statically by the root layout', () => {
		expect(script).toContain("import Deferred from '#lib/components/app/Deferred.svelte'");
		expect(script).not.toMatch(/from\s+'[^']*(sonner|AppToaster)[^']*'/);
	});

	it('is loaded with import()', () => {
		expect(layout).toContain("import('#lib/components/app/AppToaster.svelte')");
	});
});
