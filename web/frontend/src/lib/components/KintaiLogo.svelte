<script lang="ts">
  interface Props {
    size?: number;
  }
  let { size = 32 }: Props = $props();
</script>

<svg
  xmlns="http://www.w3.org/2000/svg"
  viewBox="0 0 64 64"
  width={size}
  height={size}
  role="img"
  aria-label="kintai logo"
>
  <defs>
    <linearGradient id="kintai-bg" x1="0" y1="0" x2="0" y2="1">
      <stop offset="0%" stop-color="#0f172a" />
      <stop offset="100%" stop-color="#1e293b" />
    </linearGradient>
    <linearGradient id="kintai-border" x1="0" y1="0" x2="1" y2="1">
      <stop offset="0%" stop-color="#7dd3fc" />
      <stop offset="55%" stop-color="#38bdf8" />
      <stop offset="100%" stop-color="#0284c7" />
    </linearGradient>
    <linearGradient id="kintai-header" x1="0" y1="0" x2="1" y2="0">
      <stop offset="0%" stop-color="#0284c7" stop-opacity="0.35" />
      <stop offset="100%" stop-color="#38bdf8" stop-opacity="0.18" />
    </linearGradient>
  </defs>
  <rect x="18" y="3.5" width="4.5" height="9.5" rx="2.25" fill="url(#kintai-border)" />
  <rect x="41.5" y="3.5" width="4.5" height="9.5" rx="2.25" fill="url(#kintai-border)" />
  <rect x="6" y="8.5" width="52" height="51" rx="11" fill="url(#kintai-bg)" stroke="url(#kintai-border)" stroke-width="2.6" />
  <path
    d="M 7.3 19.5 L 7.3 19.5 Q 7.3 9.8 17 9.8 L 47 9.8 Q 56.7 9.8 56.7 19.5 L 56.7 20.5 L 7.3 20.5 Z"
    fill="url(#kintai-header)"
  />
  <line x1="8" y1="20.5" x2="56" y2="20.5" stroke="#38bdf8" stroke-opacity="0.32" stroke-width="1.1" />
  <rect x="9.5" y="12" width="45" height="44" rx="8" fill="none" stroke="#38bdf8" stroke-opacity="0.22" stroke-width="1" />
  <text
    x="28.5"
    y="47.5"
    text-anchor="middle"
    fill="#e0f2fe"
    font-family="'Noto Sans CJK JP', 'Hiragino Kaku Gothic ProN', 'Yu Gothic', 'Meiryo', sans-serif"
    font-size="27"
    font-weight="700"
  >勤</text>
  <circle cx="48.5" cy="48.5" r="10.5" fill="#0f172a" stroke="url(#kintai-border)" stroke-width="2.2" />
  <circle cx="48.5" cy="48.5" r="7.5" fill="none" stroke="#38bdf8" stroke-opacity="0.28" stroke-width="1" />
  <path d="M 48.5 43.2 L 48.5 48.5 L 52.5 50.6" fill="none" stroke="#7dd3fc" stroke-width="2.1" stroke-linecap="round" stroke-linejoin="round" />
  <circle cx="48.5" cy="48.5" r="1.2" fill="#e0f2fe" />
</svg>
