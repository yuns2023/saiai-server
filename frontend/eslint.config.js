// ESLint 9 flat config. Same rule set as the former .eslintrc.cjs:
// eslint:recommended + vue3-essential + @typescript-eslint/recommended, with
// vue-eslint-parser (TypeScript inside) for every linted file.
import js from '@eslint/js'
import tsPlugin from '@typescript-eslint/eslint-plugin'
import tsParser from '@typescript-eslint/parser'
import vue from 'eslint-plugin-vue'
import globals from 'globals'
import vueParser from 'vue-eslint-parser'

export default [
  {
    // Former .eslintignore (any depth, as before) plus eslintrc's default of
    // skipping dot-files; node_modules is ignored by default. coverage/ holds
    // generated vitest reports.
    ignores: [
      '**/.*',
      '!**/.eslintrc.*',
      '**/dist/',
      '**/coverage/',
      '**/vite.config.js',
      '**/vite.config.d.ts'
    ]
  },
  {
    files: ['**/*.{vue,js,jsx,cjs,mjs,ts,tsx,cts,mts}']
  },
  js.configs.recommended,
  ...vue.configs['flat/essential'],
  ...tsPlugin.configs['flat/recommended'],
  {
    languageOptions: {
      parser: vueParser,
      parserOptions: {
        parser: tsParser,
        ecmaVersion: 'latest',
        sourceType: 'module',
        extraFileExtensions: ['.vue']
      },
      // globals 13.x is the set eslintrc's env used; newer majors add names
      // that no-undef would then accept.
      globals: {
        ...globals.browser,
        ...globals.es2021,
        ...globals.node
      }
    },
    rules: {
      'no-constant-condition': 'off',
      'no-mixed-spaces-and-tabs': 'off',
      'no-useless-escape': 'off',
      'no-unused-vars': 'off',
      '@typescript-eslint/no-unused-vars': [
        'warn',
        { argsIgnorePattern: '^_', varsIgnorePattern: '^_' }
      ],
      '@typescript-eslint/no-empty-object-type': 'off',
      '@typescript-eslint/no-unsafe-function-type': 'off',
      '@typescript-eslint/no-wrapper-object-types': 'off',
      '@typescript-eslint/ban-ts-comment': 'off',
      '@typescript-eslint/no-explicit-any': 'off',
      // eslintrc's plugin:vue/vue3-essential applied these to every file;
      // the flat preset scopes them to *.vue.
      'vue/comment-directive': 'error',
      'vue/jsx-uses-vars': 'error',
      'vue/multi-word-component-names': 'off',
      'vue/no-use-v-if-with-v-for': 'off'
    }
  }
]
