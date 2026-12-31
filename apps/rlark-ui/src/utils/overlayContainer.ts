// Keep portalled overlays inside the current theme, including on the
// standalone first-sign-in screen where the app shell is not mounted.
export function overlayContainer(): HTMLElement {
  return (
    document.querySelector<HTMLElement>(
      ".app-shell, .account-first-password",
    ) ?? document.body
  );
}
