/** @type {import('tailwindcss').Config} */
export default {
  darkMode: ['class'],
  content: ['./index.html', './src/**/*.{ts,tsx}'],
  theme: {
    extend: {
      colors: {
        navy: {
          50: '#f2f5fb',
          100: '#e4eaf6',
          200: '#c8d5ec',
          300: '#9db4dc',
          400: '#6c8bc7',
          500: '#4a6cb0',
          600: '#395393',
          700: '#2f4376',
          800: '#283963',
          900: '#1e2a4a',
          950: '#131c33',
        },
        surface: 'hsl(var(--surface))',
        canvas: 'hsl(var(--canvas))',
        border: 'hsl(var(--border))',
        ink: 'hsl(var(--ink))',
        muted: 'hsl(var(--muted))',
      },
      borderRadius: { xl: '0.875rem', '2xl': '1.125rem' },
      fontFamily: {
        sans: ['Inter', 'ui-sans-serif', 'system-ui', 'sans-serif'],
        mono: ['JetBrains Mono', 'ui-monospace', 'SFMono-Regular', 'monospace'],
      },
    },
  },
  plugins: [],
}
