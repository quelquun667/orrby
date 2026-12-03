import { error, redirect } from '@sveltejs/kit';
import { pageFor } from '#lib/addons/registry.ts';
import { routeFor } from '#lib/auth/guard.ts';
import { session } from '#lib/auth/session.svelte.ts';
import type { PageLoad } from './$types';

/*
 * `/a/<id>` and everything under it: the screens of an added component.
 * The list of added components is read again first, so a component an admin
 * just removed (on another device, say) shows the 404 page and not a screen
 * whose API now answers 404. A session that ended since goes to the sign-in
 * page, which comes back here. The screens are loaded here, on demand:
 * nothing of a component is fetched before its page opens.
 */
export const load: PageLoad = async ({ params, parent, url }) => {
	await parent();
	if (!(await session.refreshAddons())) {
		redirect(307, routeFor(url.pathname + url.search, session.setupDone, null) ?? '/login');
	}
	const found = pageFor(session.addons, params.id);
	if (found === 'missing') error(404, 'Not found');
	if (found === 'unavailable') error(503, 'This component is not available');
	const screen = (await found.screen()).default;
	return { screen, rest: params.rest ?? '' };
};
