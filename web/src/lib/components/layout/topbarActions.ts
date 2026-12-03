import { getContext, setContext } from 'svelte';

// Topbar renders its `menuActions` snippet in two places: inline as outline
// buttons, and inside the "…" overflow menu. A TopbarAction asks this context
// which one it is in, so a page writes each action once.
const MENU_KEY = Symbol('topbar-menu');

export function setTopbarMenuScope(): void {
  setContext(MENU_KEY, true);
}

export function inTopbarMenu(): boolean {
  return getContext<boolean | undefined>(MENU_KEY) === true;
}
