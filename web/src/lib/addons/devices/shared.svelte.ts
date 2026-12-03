import { devicesApi } from './index.ts';
import { DevicesStore } from './store.svelte.ts';

/**
 * The one store of this browser (see store.svelte.ts). Only the Devices chunk
 * imports it: nothing is created, and nothing opened, before the component is
 * added and its host starts it.
 */
export const devices = new DevicesStore(devicesApi);
