import Lean
import Scheduler

open Lean

-- Include private and generated proofs. Fail if a theorem gains a
-- dependency outside Lean's three standard logical assumptions.
run_cmd do
  let env ← getEnv
  let mods := #[`Scheduler]
  let allowed := #[`propext, `Classical.choice, `Quot.sound]
  for required in #[`Scheduler.eligible_exact,
      `Scheduler.one_run,
      `Scheduler.starts,
      `Scheduler.stale,
      `Scheduler.wakes_survive,
      `Scheduler.drain_blocks,
      `Scheduler.fatal_stops,
      `Scheduler.coalesce,
      `Scheduler.retry_floor,
      `Scheduler.check_consumed,
      `Scheduler.bounded,
      `Scheduler.full,
      `Scheduler.no_partial,
      `Scheduler.fits,
      `Scheduler.protect_max,
      `Scheduler.protected_capacity,
      `Scheduler.available_to_later,
      `Scheduler.join_exact, `Scheduler.quiesce_live, `Scheduler.escalate,
      `Scheduler.stays_sealed, `Scheduler.barrier_trace, `Scheduler.last_finishes,
      `Scheduler.coexist_iff, `Scheduler.registration_order, `Scheduler.within_iff,
      `Scheduler.step_exact, `Scheduler.rejected, `Scheduler.register_safe, `Scheduler.accepted_safe, `Scheduler.prefix_safe,
      `Scheduler.accepts_exact, `Scheduler.commute, `Scheduler.permute,
      `Scheduler.destination_independent, `Scheduler.registration_examples, `Scheduler.restore] do
    unless (env.find? required).any (·.isTheorem) do
      throwError "Missing scheduler theorem {required}"
  let mut thms : Nat := 0
  for (name, info) in env.constants.toList do
    if let some index := env.getModuleIdxFor? name then
      if mods.contains env.allImportedModuleNames[index.toNat]! then
        if let .axiomInfo _ := info then
          throwError "Unexpected assumption {name}"
        for a in ← Lean.collectAxioms name do
            unless allowed.contains a do
              throwError "Theorem {name} depends on {a}"
        if info.isTheorem then thms := thms + 1
  logInfo m!"{mods.size} modules, {thms} checked theorem declarations."
