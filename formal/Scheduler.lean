import Std
namespace Scheduler

-- CAMP-03, CAMP-04 and NS-13. Natural ticks. Zero denotes no requested check.
structure Slot where
  generation : Nat := 0
  running : Bool := false
  pending : Bool := true
  draining : Bool := false
  due : Nat := 0
  floor : Nat := 0
  deriving DecidableEq, Repr

def eligible (s : Slot) (now : Nat) : Bool :=
  !s.draining && !s.running && decide (s.floor ≤ now) &&
    (s.pending || (s.due != 0 && decide (s.due ≤ now)))

def claim (s : Slot) (now : Nat) : Slot :=
  if eligible s now then
    { s with generation := s.generation + 1, running := true, pending := false,
             due := if now < s.due then s.due else 0 }
  else s

def wake (s : Slot) := if s.draining then s else {s with pending := true}

def earlier (a b : Nat) : Nat := if a = 0 then b else if b = 0 then a else min a b

def finish (s : Slot) (run : Nat) (more fatal : Bool) (next retry : Nat) : Slot :=
  if s.running && run == s.generation then
    { s with running := false, pending := s.pending || more,
             due := earlier s.due next, floor := retry, draining := s.draining || fatal }
  else s

theorem eligible_exact (s : Slot) (n : Nat) :
    eligible s n = true ↔ s.draining = false ∧ s.running = false ∧ s.floor ≤ n ∧
    (s.pending = true ∨ (s.due ≠ 0 ∧ s.due ≤ n)) := by
  simp [eligible, and_assoc]

theorem one_run (s : Slot) (n : Nat) (h : s.running = true) : claim s n = s := by
  simp [claim, eligible, h]

theorem starts : (claim {} 0).running = true := by decide

theorem stale (s : Slot) (r next retry : Nat) (more fatal : Bool) (h : r ≠ s.generation) :
    finish s r more fatal next retry = s := by simp [finish,h]

theorem wakes_survive (s : Slot) (m : Bool) (t u : Nat)
    (h : s.running = true) (d : s.draining = false) :
    (finish (wake s) s.generation m false t u).pending = true := by simp [wake, finish, h, d]

theorem drain_blocks (s : Slot) (n : Nat) (h : s.draining = true) :
    claim s n = s := by simp [claim, eligible, h]

theorem fatal_stops (s : Slot) (b : Bool) (u v : Nat) (h : s.running = true) :
    (finish s s.generation b true u v).draining = true := by simp [finish,h]

theorem coalesce (s : Slot) : wake (wake s) = wake s := by
  by_cases h : s.draining = true <;> simp [wake, h]

theorem retry_floor (s : Slot) (n : Nat) (h : n < s.floor) :
    claim (wake s) n = wake s := by
  by_cases d : s.draining = true <;> simp [claim, eligible, wake, d, Nat.not_le.mpr h]

theorem check_consumed (s : Slot) (n : Nat) (h : eligible s n = true) (d : s.due ≤ n) :
    (claim s n).due = 0 := by simp [claim, h, Nat.not_lt.mpr d]

-- NS-12. Project an atomic reservation onto any one resource. The other
-- resources must fit too. A release credits the measured cost of joined work.
inductive Event where
  | reserve (amount : Nat) (othersFit : Bool)
  | release (amount : Nat)

def change (limit use : Nat) : Event → Nat
  | .reserve n ok => if ok ∧ use + n ≤ limit then use + n else use
  | .release n => use - n

inductive Reach (limit : Nat) : Nat → Prop
  | empty : Reach limit 0
  | step {u : Nat} : Reach limit u → (e : Event) → Reach limit (change limit u e)

theorem bounded {cap used : Nat} (h : Reach cap used) : used ≤ cap := by
  induction h with
  | empty => simp
  | step prev e ih =>
    cases e <;> simp only [change]
    · split <;> omega
    · omega

theorem full (lim u n : Nat) (ok : Bool) (h : lim < u + n) :
    change lim u (.reserve n ok) = u := by simp [change, Nat.not_le.mpr h]

theorem no_partial (lim u n : Nat) : change lim u (.reserve n false) = u := by simp [change]

theorem fits (lim u n : Nat) (h : u + n ≤ lim) :
    change lim u (.reserve n true) = u + n := by simp [change,h]

theorem restore (lim u n : Nat) (h : u + n ≤ lim) :
    change lim (change lim u (.reserve n true)) (.release n) = u := by
  rw [fits lim u n h]
  simp [change]
-- A selection pass examines a fixed snapshot of free capacity.
-- Protect the largest request seen at each resource, without charging it.
def surplus (available previous request : Nat) : Nat :=
  min previous (available - request)

theorem protect_max (a x y : Nat) :
    surplus a (a - x) y = a - max x y := by unfold surplus; omega

theorem protected_capacity (a x y n : Nat) (h : n ≤ surplus a (a - x) y) :
    n + min a (max x y) ≤ a := by rw [protect_max] at h; omega

theorem available_to_later (a x y n : Nat) (h : max x y + n ≤ a) :
    n ≤ surplus a (a - x) y := by rw [protect_max]; omega
end Scheduler
