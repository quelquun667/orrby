import { redirect } from '@sveltejs/kit';

// "/admin" has no page of its own: the first tab is the landing page.
export function load() {
	redirect(307, '/admin/overview');
}
