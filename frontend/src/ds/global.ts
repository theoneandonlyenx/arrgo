import { fontFaces } from './fonts';

// Tokens live on :root so every shadow root inherits them.
const css = `
${fontFaces}
:root {
    color-scheme: light;
    --paper: #f4f1ea;
    --raised: #fbfaf6;
    --wash: #ece8dd;
    --wash-2: #e1ddd0;
    --line: #e1ddd2;
    --line-2: #cfc9bb;
    --ink: #16150f;
    --ink-2: #3b382f;
    --mute: #6b665a;
    --signal: #bf3512;
    --signal-wash: #f6e4dc;
    --on-signal: #fff;
    --tint-0: #e4dccb; --tint-1: #d6dccf; --tint-2: #d9d3c3; --tint-3: #d2d8de; --tint-4: #e8dfc4;
    --ok: #2a7347;
    --font: "Instrument Sans", ui-sans-serif, system-ui, -apple-system, "Segoe UI", sans-serif;
    --mono: "JetBrains Mono", ui-monospace, SFMono-Regular, Menlo, monospace;
    --pill: 999px;
    --card: 14px;
    --tile: 8px;
    --rail: 208px;
}
:root[data-theme="dark"] {
    color-scheme: dark;
    --paper: #2b2823;
    --raised: #34312b;
    --wash: #3d3a33;
    --wash-2: #4a463d;
    --line: #443f37;
    --line-2: #58534a;
    --ink: #efeadd;
    --ink-2: #d3cdbd;
    --mute: #a8a291;
    --signal: #ec7650;
    --signal-wash: #4a2f26;
    --on-signal: #1f1b16;
    --ok: #78c093;
    --tint-0: #413c31; --tint-1: #38403a; --tint-2: #3f3b33; --tint-3: #363c44; --tint-4: #453f2e;
}
*, *::before, *::after { box-sizing: border-box; }
html, body { margin: 0; background: var(--paper); color: var(--ink); font-family: var(--font); font-size: 16px; line-height: 1.4; -webkit-font-smoothing: antialiased; -webkit-tap-highlight-color: transparent; }
:focus-visible { outline: 2px solid var(--ink); outline-offset: 2px; }
::selection { background: var(--wash-2); }
@media (prefers-reduced-motion: reduce) { * { animation-duration: 0.01ms !important; transition-duration: 0.01ms !important; } }
`;

const style = document.createElement('style');
style.id = 'arrgo-global';
style.textContent = css;
document.head.appendChild(style);
