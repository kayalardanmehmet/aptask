import type { DependencyMode, Task } from '../types/api';

export interface TaskDependencyState {
  parent: Task | null;
  mode: DependencyMode;
  isBlocked: boolean;
  isParentProblem: boolean; // parent failed or cancelled
  isStacked: boolean;
  parentUpdatedAfterStart: boolean;
}

export function getTaskDependencyState(
  task: Task,
  tasksById: Map<string, Task>
): TaskDependencyState {
  const mode: DependencyMode = task.dependency_mode === 'stack_branch' ? 'stack_branch' : 'wait_merge';
  const parentId = task.depends_on_task_id || null;
  const parent = parentId ? tasksById.get(parentId) ?? null : null;

  if (!parent) {
    return {
      parent: null,
      mode,
      isBlocked: false,
      isParentProblem: false,
      isStacked: false,
      parentUpdatedAfterStart: false,
    };
  }

  const isDone = parent.status === 'done';
  const isInReview = parent.status === 'in_review';
  const satisfied = isDone || (mode === 'stack_branch' && isInReview);

  const isTerminal = task.status === 'done' || task.status === 'cancelled';
  const isBlocked = !isTerminal && !satisfied && (task.status === 'ready' || task.status === 'backlog');
  const isParentProblem =
    !isTerminal && (parent.status === 'failed' || parent.status === 'cancelled');

  const isStacked = mode === 'stack_branch';
  let parentUpdatedAfterStart = false;
  if (
    isStacked &&
    !isTerminal &&
    !isDone &&
    task.started_at &&
    parent.updated_at &&
    task.base_branch &&
    parent.branch_name &&
    task.base_branch === parent.branch_name
  ) {
    const childStart = Date.parse(task.started_at);
    const parentUpdate = Date.parse(parent.updated_at);
    if (!Number.isNaN(childStart) && !Number.isNaN(parentUpdate) && parentUpdate - childStart > 5000) {
      parentUpdatedAfterStart = true;
    }
  }

  return {
    parent,
    mode,
    isBlocked,
    isParentProblem,
    isStacked,
    parentUpdatedAfterStart,
  };
}

/**
 * Returns tasks in the same component that can safely be selected as a parent dependency
 * (excluding currentTaskId and any descendant of currentTaskId to prevent cycles).
 */
export function getEligibleParentTasks(
  tasks: Task[],
  componentId: string,
  currentTaskId?: string
): Task[] {
  const blockedIds = new Set<string>();
  if (currentTaskId) {
    blockedIds.add(currentTaskId);
    let expanded = true;
    while (expanded) {
      expanded = false;
      for (const item of tasks) {
        if (item.depends_on_task_id && blockedIds.has(item.depends_on_task_id) && !blockedIds.has(item.id)) {
          blockedIds.add(item.id);
          expanded = true;
        }
      }
    }
  }

  const eligible = tasks.filter(
    (t) => t.component_id === componentId && !blockedIds.has(t.id)
  );

  // Put active/in-review tasks first, done/cancelled later, newest seq first within each group.
  return eligible.sort((a, b) => {
    const aArchived = a.status === 'done' || a.status === 'cancelled' ? 1 : 0;
    const bArchived = b.status === 'done' || b.status === 'cancelled' ? 1 : 0;
    if (aArchived !== bArchived) return aArchived - bArchived;
    return b.seq_num - a.seq_num;
  });
}
