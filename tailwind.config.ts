import type { Config } from 'tailwindcss'

const config: Config = {
  content: ['./index.html', './src/**/*.{ts,tsx}'],
  theme: {
    extend: {
      colors: {
        skype: {
          DEFAULT: 'rgb(var(--skype-rgb) / <alpha-value>)',
          deep: 'rgb(var(--skype-deep-rgb) / <alpha-value>)',
          ink: 'rgb(var(--skype-ink-rgb) / <alpha-value>)',
          soft: 'rgb(var(--skype-soft-rgb) / <alpha-value>)',
          btn: 'rgb(var(--skype-btn-rgb) / <alpha-value>)',
        },
        sky2: {
          50: 'rgb(var(--sky2-50-rgb) / <alpha-value>)',
          100: 'rgb(var(--sky2-100-rgb) / <alpha-value>)',
          200: 'rgb(var(--sky2-200-rgb) / <alpha-value>)',
          300: 'rgb(var(--sky-300-rgb) / <alpha-value>)',
          700: 'rgb(var(--sky2-700-rgb) / <alpha-value>)',
          glow: 'rgb(var(--sky-glow-rgb) / <alpha-value>)',
        },
        coral: {
          DEFAULT: 'rgb(var(--coral-rgb) / <alpha-value>)',
          soft: 'rgb(var(--coral-soft-rgb) / <alpha-value>)',
          deep: 'rgb(var(--coral-deep-rgb) / <alpha-value>)',
        },
        gold: {
          DEFAULT: 'rgb(var(--gold-rgb) / <alpha-value>)',
          deep: 'rgb(var(--gold-deep-rgb) / <alpha-value>)',
          soft: 'rgb(var(--gold-soft-rgb) / <alpha-value>)',
        },
        whisper: {
          DEFAULT: 'rgb(var(--whisper-rgb) / <alpha-value>)',
          deep: 'rgb(var(--whisper-deep-rgb) / <alpha-value>)',
          50: 'rgb(var(--whisper-50-rgb) / <alpha-value>)',
          100: 'rgb(var(--whisper-100-rgb) / <alpha-value>)',
          200: 'rgb(var(--whisper-200-rgb) / <alpha-value>)',
          300: 'rgb(var(--whisper-300-rgb) / <alpha-value>)',
        },
        ink: {
          900: 'rgb(var(--ink-900-rgb) / <alpha-value>)',
          800: 'rgb(var(--ink-800-rgb) / <alpha-value>)',
          700: 'rgb(var(--ink-700-rgb) / <alpha-value>)',
          600: 'rgb(var(--ink-600-rgb) / <alpha-value>)',
          500: 'rgb(var(--ink-500-rgb) / <alpha-value>)',
          400: 'rgb(var(--ink-400-rgb) / <alpha-value>)',
          300: 'rgb(var(--ink-300-rgb) / <alpha-value>)',
          200: 'rgb(var(--ink-200-rgb) / <alpha-value>)',
          100: 'rgb(var(--ink-100-rgb) / <alpha-value>)',
          50: 'rgb(var(--ink-50-rgb) / <alpha-value>)',
        },
        cloud: 'rgb(var(--cloud-rgb) / <alpha-value>)',
        paper: {
          DEFAULT: 'rgb(var(--paper-rgb) / <alpha-value>)',
          100: 'rgb(var(--paper-100-rgb) / <alpha-value>)',
        },
        avail: 'rgb(var(--avail-rgb) / <alpha-value>)',
        working: 'rgb(var(--working-rgb) / <alpha-value>)',
        thinking: 'rgb(var(--thinking-rgb) / <alpha-value>)',
        waiting: 'rgb(var(--waiting-rgb) / <alpha-value>)',
        resting: 'rgb(var(--resting-rgb) / <alpha-value>)',
      },
      fontFamily: {
        display: ['Manrope', 'system-ui', '-apple-system', 'sans-serif'],
        body: ['Manrope', 'system-ui', 'sans-serif'],
        mono: ['JetBrains Mono', 'monospace'],
      },
      boxShadow: {
        window: '0 50px 100px -20px rgba(0, 0, 0, 0.6), 0 30px 60px -30px rgba(0, 0, 0, 0.65), 0 0 0 1px rgba(255, 255, 255, 0.04)',
        pop: '0 12px 28px -8px rgba(0, 0, 0, 0.5), 0 0 0 1px rgba(255, 255, 255, 0.04)',
        soft: '0 2px 8px -2px rgba(0, 0, 0, 0.35)',
      },
      animation: {
        'pulse-soft': 'pulse-soft 1.5s ease-in-out infinite',
        'rise': 'rise 0.5s cubic-bezier(0.2, 0.8, 0.2, 1) backwards',
        'drift': 'drift 40s ease-in-out infinite',
        'bounce-dot': 'bounce-dot 1.2s ease-in-out infinite',
        'shine': 'shine 2s linear infinite',
        'fade-in': 'fade-in 200ms ease-out',
        'slide-in-right': 'slide-in-right 220ms cubic-bezier(0.2, 0.8, 0.2, 1)',
      },
      keyframes: {
        'pulse-soft': {
          '0%, 100%': { opacity: '1', transform: 'scale(1)' },
          '50%': { opacity: '0.4', transform: 'scale(0.7)' },
        },
        'rise': {
          'from': { opacity: '0', transform: 'translateY(8px)' },
          'to': { opacity: '1', transform: 'translateY(0)' },
        },
        'drift': {
          '0%, 100%': { transform: 'translate(0, 0)' },
          '50%': { transform: 'translate(60px, 30px)' },
        },
        'bounce-dot': {
          '0%, 60%, 100%': { transform: 'translateY(0)', opacity: '0.5' },
          '30%': { transform: 'translateY(-4px)', opacity: '1' },
        },
        'shine': {
          '0%': { transform: 'translateX(-100%)' },
          '100%': { transform: 'translateX(100%)' },
        },
        'fade-in': {
          'from': { opacity: '0' },
          'to':   { opacity: '1' },
        },
        'slide-in-right': {
          'from': { transform: 'translateX(100%)' },
          'to':   { transform: 'translateX(0)' },
        },
      },
    },
  },
  plugins: [],
}

export default config
