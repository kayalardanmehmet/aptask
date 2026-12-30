# Security Policy

## Overview

`aptask` executes autonomous AI coding CLI tools (`agy`, `claude`, etc.) on developer workstations inside isolated `git worktree` directories. Security boundaries—both on the self-hosted server and on local worker machines—are a first-class priority.

## Built-in Security Design

1. **Closed-Team Authentication:** Public registration is disabled by default. Only the bootstrapped administrator can invite team members and mint worker tokens.
2. **Worktree Isolation:** Worker daemons never mutate the primary checkout of a repository; every task runs in a dedicated `git worktree` and branch.
3. **Execution Guardrails:** Every autonomous run enforces configurable timeouts and system-level prompt guardrails prohibiting force pushes, direct commits to protected branches, or filesystem modifications outside the assigned worktree.
4. **Remote Kill Switch:** Active tasks can be terminated immediately from the Web/Mobile PWA (`SIGTERM` process group cleanup).

## Reporting a Vulnerability

Please **do not** open a public GitHub issue for security vulnerabilities.

Instead, report suspected vulnerabilities privately via GitHub's **Private Vulnerability Reporting** ("Report a vulnerability" under the repository's **Security** tab). Include:
- Affected component (`server`, `cli`, `web`, or deployment configuration)
- Steps to reproduce or proof-of-concept
- Potential impact

We aim to acknowledge reports within 48 hours and coordinate a fix before public disclosure.
