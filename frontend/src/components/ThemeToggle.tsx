import React from 'react';
import { Moon, Sun } from 'lucide-react';
import { Theme } from '../theme';

interface ThemeToggleProps {
  theme: Theme;
  onChange: (theme: Theme) => void;
  compact?: boolean;
}

export const ThemeToggle: React.FC<ThemeToggleProps> = ({ theme, onChange, compact = false }) => {
  if (compact) {
    const next: Theme = theme === 'dark' ? 'light' : 'dark';
    return (
      <button
        type="button"
        onClick={() => onChange(next)}
        title={theme === 'dark' ? 'Включить светлую тему' : 'Включить тёмную тему'}
        aria-label={theme === 'dark' ? 'Включить светлую тему' : 'Включить тёмную тему'}
        className="flex h-10 w-10 cursor-pointer items-center justify-center rounded-lg border border-[var(--border-subtle)] bg-[var(--bg-surface)] text-[var(--text-secondary)] transition-colors duration-150 hover:border-[var(--border-strong)] hover:text-[var(--text-primary)]"
      >
        {theme === 'dark' ? <Sun className="h-4 w-4" /> : <Moon className="h-4 w-4" />}
      </button>
    );
  }

  return (
    <div
      role="radiogroup"
      aria-label="Тема оформления"
      className="grid grid-cols-2 rounded-lg border border-[var(--border-subtle)] bg-[var(--bg-inset)] p-0.5 text-[13px]"
    >
      <button
        type="button"
        role="radio"
        aria-checked={theme === 'light'}
        onClick={() => onChange('light')}
        className={`flex min-h-8 cursor-pointer items-center justify-center gap-1.5 rounded-md px-2.5 py-1 font-medium transition-colors duration-150 ${
          theme === 'light'
            ? 'border border-[var(--border-subtle)] bg-[var(--bg-surface)] text-[var(--accent-text)] shadow-xs'
            : 'border border-transparent text-[var(--text-secondary)] hover:text-[var(--text-primary)]'
        }`}
      >
        <Sun className="h-3.5 w-3.5" />
        Светлая
      </button>
      <button
        type="button"
        role="radio"
        aria-checked={theme === 'dark'}
        onClick={() => onChange('dark')}
        className={`flex min-h-8 cursor-pointer items-center justify-center gap-1.5 rounded-md px-2.5 py-1 font-medium transition-colors duration-150 ${
          theme === 'dark'
            ? 'border border-[var(--border-subtle)] bg-[var(--bg-surface)] text-[var(--accent-text)] shadow-xs'
            : 'border border-transparent text-[var(--text-secondary)] hover:text-[var(--text-primary)]'
        }`}
      >
        <Moon className="h-3.5 w-3.5" />
        Тёмная
      </button>
    </div>
  );
};
