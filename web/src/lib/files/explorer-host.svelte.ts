import type { Component } from 'svelte';

/*
 * The explorer's routes (a folder, a space root, "My files", the recent files,
 * the favorites) draw nothing themselves: each one hands the explorer's
 * component to the app layout, which draws it for all of them (#199). Going
 * from one folder to another then keeps the page, its list and its
 * measurements, and only the rows change. The component is handed over by the
 * route's own chunk, so the opening on the home page does not load it; it
 * reads the route's place itself (ExplorerRoute.svelte).
 */
export const explorerHost = $state<{ page: Component | null }>({ page: null });
