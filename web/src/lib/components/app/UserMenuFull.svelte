<script lang="ts">
	import KeyboardIcon from '@lucide/svelte/icons/keyboard';
	import LogOutIcon from '@lucide/svelte/icons/log-out';
	import MonitorIcon from '@lucide/svelte/icons/monitor';
	import MoonIcon from '@lucide/svelte/icons/moon';
	import SettingsIcon from '@lucide/svelte/icons/settings';
	import SunIcon from '@lucide/svelte/icons/sun';
	import UserRoundIcon from '@lucide/svelte/icons/user-round';
	import { onMount } from 'svelte';
	import { goto } from '$app/navigation';
	import { resolve } from '$app/paths';
	import { pending } from '#lib/forms/pending.svelte.ts';
	import * as DropdownMenu from '#lib/components/ui/dropdown-menu/index.ts';
	import { comingSoon } from '#lib/files/actions-gate.ts';
	import { getLocale, LOCALE_NAMES, locales, setLocale, type Locale } from '#lib/i18n/locale.ts';
	import { session } from '#lib/auth/session.svelte.ts';
	import {
		language_label,
		menu_account,
		menu_log_out,
		menu_settings,
		shortcuts_title,
		theme_dark,
		theme_label,
		theme_light,
		theme_system,
		user_menu_label
	} from '#lib/paraglide/messages.js';
	import { shell } from '#lib/shell/shell.svelte.ts';
	import { theme } from '#lib/theme/theme.svelte.ts';
	import type { ThemePreference } from '#lib/theme/theme.ts';
	import UserMenuFace, { triggerClass } from './UserMenuFace.svelte';

	/*
	 * The menu itself, loaded after the first screen (UserMenu.svelte shows the
	 * button until then). `openOnMount`: the person pressed the button before
	 * this code was there, so the menu opens as soon as it is.
	 */
	let {
		collapsed = false,
		tall = false,
		openOnMount = false
	}: { collapsed?: boolean; tall?: boolean; openOnMount?: boolean } = $props();

	let open = $state(false);
	onMount(() => {
		if (openOnMount) open = true;
	});

	const THEMES = [
		{ value: 'light', label: theme_light, icon: SunIcon },
		{ value: 'dark', label: theme_dark, icon: MoonIcon },
		{ value: 'system', label: theme_system, icon: MonitorIcon }
	] as const;

	const name = $derived(session.user?.username ?? '');

	// The session ends even if the server cannot be reached: the cookie is
	// what the server checks, and it expires by itself.
	async function signOut() {
		try {
			await session.logout();
		} catch {
			// Nothing to tell the person: they are signed out here either way.
		}
		await goto(resolve('/login'));
	}

	// Pending changes ask first: "Stay" keeps the session, nothing is signed out.
	const logOut = () => pending.askBeforeLeaving(signOut);
</script>

<DropdownMenu.Root bind:open>
	<DropdownMenu.Trigger aria-label={user_menu_label()} class={triggerClass(collapsed, tall)}>
		<UserMenuFace {name} {collapsed} />
	</DropdownMenu.Trigger>
	<DropdownMenu.Content side={collapsed ? 'right' : 'top'} align="start" class="min-w-56">
		<DropdownMenu.Label>{name}</DropdownMenu.Label>
		<DropdownMenu.Separator />
		<DropdownMenu.Group>
			<DropdownMenu.GroupHeading>{theme_label()}</DropdownMenu.GroupHeading>
			<DropdownMenu.RadioGroup
				value={theme.preference}
				onValueChange={(value) => theme.set(value as ThemePreference)}
			>
				{#each THEMES as option (option.value)}
					<DropdownMenu.RadioItem value={option.value}>
						<option.icon aria-hidden="true" />
						{option.label()}
					</DropdownMenu.RadioItem>
				{/each}
			</DropdownMenu.RadioGroup>
		</DropdownMenu.Group>
		<DropdownMenu.Separator />
		<DropdownMenu.Group>
			<DropdownMenu.GroupHeading>{language_label()}</DropdownMenu.GroupHeading>
			<DropdownMenu.RadioGroup
				value={getLocale()}
				onValueChange={(value) => setLocale(value as Locale)}
			>
				{#each locales as locale (locale)}
					<DropdownMenu.RadioItem value={locale}>
						{LOCALE_NAMES[locale]}
					</DropdownMenu.RadioItem>
				{/each}
			</DropdownMenu.RadioGroup>
		</DropdownMenu.Group>
		<DropdownMenu.Separator />
		<DropdownMenu.Item onSelect={() => (shell.helpOpen = true)} class="max-md:hidden">
			<KeyboardIcon aria-hidden="true" />
			{shortcuts_title()}
		</DropdownMenu.Item>
		<DropdownMenu.Item onSelect={() => goto(resolve('/(app)/account'))}>
			<UserRoundIcon aria-hidden="true" />
			{menu_account()}
		</DropdownMenu.Item>
		<DropdownMenu.Item onSelect={comingSoon}>
			<SettingsIcon aria-hidden="true" />
			{menu_settings()}
		</DropdownMenu.Item>
		<DropdownMenu.Item onSelect={logOut}>
			<LogOutIcon aria-hidden="true" />
			{menu_log_out()}
		</DropdownMenu.Item>
	</DropdownMenu.Content>
</DropdownMenu.Root>
