// The path of a component's page, read by the app layout at every opening:
// kept apart from tabs.ts, whose tab labels would add their messages to the
// JavaScript that runs before the first screen.

/** The id of the component whose page is open (/admin/components/<id>), null on any other page. */
export function componentPageId(pathname: string): string | null {
	const match = /^\/admin\/components\/([^/]+)\/?$/.exec(pathname);
	return match ? decodeURIComponent(match[1]) : null;
}
