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

namespace Scheduler

-- CAMP-05/06. Events linearize under the pool lock. The counter includes
-- admitted callbacks until they return, including a callback on a Stream.
inductive Gate where
  | accepting | quiet | cancelling
  deriving DecidableEq, Repr

structure Life where
  gate : Gate := .accepting
  active : Nat := 0
  deriving DecidableEq, Repr

inductive Action where
  | start | quiesce | cancel | complete | fail
  deriving DecidableEq, Repr

def advance (s : Life) : Action → Life
  | .start => if s.gate = .accepting then {s with active := s.active + 1} else s
  | .quiesce => if s.gate = .accepting then {s with gate := .quiet} else s
  | .cancel => {s with gate := .cancelling}
  | .complete => {s with active := s.active - 1}
  | .fail => ⟨.cancelling, s.active - 1⟩

def joined (s : Life) := s.gate != .accepting && s.active == 0

theorem join_exact (s : Life) :
    joined s = true ↔ s.gate ≠ .accepting ∧ s.active = 0 := by simp [joined]

theorem quiesce_live (n : Nat) :
    advance ⟨.accepting,n⟩ .quiesce = ⟨.quiet,n⟩ := rfl

theorem escalate (s : Life) :
    advance (advance s .quiesce) .cancel = ⟨.cancelling, s.active⟩ := by
  cases s with | mk g _ => cases g <;> rfl

theorem stays_sealed (s : Life) (a : Action) (h : s.gate ≠ .accepting) :
    (advance s a).gate ≠ .accepting ∧ (advance s a).active ≤ s.active := by
  cases a <;> simp [advance,h]

theorem barrier_trace (s : Life) (xs : List Action) (h : s.gate ≠ .accepting) :
    (xs.foldl advance s).gate ≠ .accepting ∧ (xs.foldl advance s).active ≤ s.active := by
  induction xs generalizing s with
  | nil => exact ⟨h,Nat.le_refl _⟩
  | cons a rest ih =>
    obtain ⟨closed,cap⟩ := stays_sealed s a h
    obtain ⟨finalClosed,finalCap⟩ := ih _ closed
    exact ⟨finalClosed, Nat.le_trans finalCap cap⟩

theorem last_finishes (g : Gate) (h : g ≠ .accepting) :
    joined (advance ⟨g,1⟩ .complete) = true := by simp [join_exact,advance,h]

example : joined ([.start,.quiesce,.cancel].foldl advance {}) = false := by decide
example : joined ([.start,.quiesce,.complete].foldl advance {}) = true := by decide
end Scheduler

namespace Scheduler
-- CAMP-07. Compare against the remaining budget so addition cannot wrap.
def coexist (cap held incoming : Nat) :=
  decide (held ≤ cap) && decide (incoming ≤ cap - held)

theorem coexist_iff (b r t : Nat) :
    coexist b r t = true ↔ r + t ≤ b := by
  simp only [coexist,Bool.and_eq_true,decide_eq_true_eq]
  omega


-- Inputs have unique IDs and valid task shapes. The receiver's argument
-- stores one less than its positive window. Counts model nonnegative Go costs.
inductive Request where
  | receiver (extra : Nat)
  | ordinary (bytes : Nat)

structure Roster where
  slots : Nat := 0
  resident : Nat := 0
  peak : Nat := 0
  deriving DecidableEq, Repr

def extend (s : Roster) : Request → Roster
  | .receiver n => { s with slots := s.slots + 1, resident := s.resident + (n+1) }
  | .ordinary n => { s with peak := max s.peak n }

def within (r b : Nat) (s : Roster) : Bool :=
  decide (s.slots ≤ r) && coexist b s.resident s.peak

theorem within_iff (r b : Nat) (s : Roster) :
    within r b s = true ↔ s.slots ≤ r ∧ s.resident + s.peak ≤ b := by
  simp [within, coexist_iff]

-- Validate before summing. Each rejection leaves the previous state intact.
def allowed (r b : Nat) (s : Roster) : Request → Bool
  | .receiver n => decide (s.slots < r) && decide (n+1 ≤ b - s.resident - s.peak)
  | .ordinary n => decide (n ≤ b - s.resident)

theorem step_exact (r b : Nat) (s : Roster) (h : within r b s) (a : Request) :
    allowed r b s a = within r b (extend s a) := by
  rw [within_iff] at h
  apply Bool.eq_iff_iff.mpr
  rw [within_iff]
  cases a <;> simp [allowed, extend] <;> omega

theorem accepted_safe (r b : Nat) (s : Roster) (h : within r b s)
    (a : Request) (ok : allowed r b s a) :
    (extend s a).slots ≤ r ∧ (extend s a).resident + (extend s a).peak ≤ b := by
  rw [step_exact r b s h a, within_iff] at ok
  exact ok

def register (r b : Nat) (s : Roster) (a : Request) : Roster :=
  if allowed r b s a then extend s a else s

theorem rejected (r b : Nat) (s : Roster) (a : Request) (h : allowed r b s a = false) :
    register r b s a = s := by simp [register, h]

theorem register_safe (r b : Nat) (s : Roster) (h : within r b s) (a : Request) :
    within r b (register r b s a) := by
  unfold register
  split
  · exact (within_iff _ _ _).mpr (accepted_safe _ _ _ h _ (by assumption))
  · exact h

def accepts (r b : Nat) (s : Roster) : List Request → Bool
  | [] => true
  | a :: xs => allowed r b s a && accepts r b (extend s a) xs

theorem prefix_safe (r b : Nat) (s : Roster) (xs : List Request) :
    within r b (xs.foldl extend s) → within r b s := by
  induction xs generalizing s with
  | nil => exact id
  | cons a xs ih =>
    intro h
    have one := ih (extend s a) h
    rw [within_iff] at one ⊢
    cases a <;> simp [extend] at one <;> omega

theorem accepts_exact (r b : Nat) (s : Roster) (xs : List Request) (h : within r b s) :
    accepts r b s xs = within r b (xs.foldl extend s) := by
  induction xs generalizing s with
  | nil => simp [accepts, h]
  | cons a xs ih =>
    rw [accepts, step_exact r b s h a, List.foldl_cons]
    by_cases ok : within r b (extend s a) = true
    · simp [ok, ih _ ok]
    · have bad := mt (prefix_safe r b (extend s a) xs) ok
      simp [ok, bad]

theorem commute (s : Roster) (a b : Request) :
    extend (extend s a) b = extend (extend s b) a := by
  cases a <;> cases b <;> simp [extend] <;> omega

theorem permute {xs ys : List Request} (h : xs.Perm ys) (s : Roster) :
    xs.foldl extend s = ys.foldl extend s := by
  induction h generalizing s with
  | nil => rfl
  | cons a _ ih => exact ih _
  | swap a b xs => simp only [List.foldl_cons, commute s b a]
  | trans _ _ h₁ h₂ => exact (h₁ s).trans (h₂ s)

theorem registration_order (r b : Nat) {xs ys : List Request} (h : xs.Perm ys) :
    accepts r b {} xs = accepts r b {} ys := by
  have z : within r b {} := by simp [within_iff]
  rw [accepts_exact _ _ _ _ z, accepts_exact _ _ _ _ z, permute h]

-- Each workload owns a fixed window. Destinations live behind its callback.
def workloads (xs : List (Nat × List String)) : List Request :=
  xs.map fun item => .receiver item.1

theorem destination_independent (r b : Nat) (xs ys : List (Nat × List String))
    (windows : xs.map Prod.fst = ys.map Prod.fst) (tasks : List Request) :
    accepts r b {} (workloads xs ++ tasks) = accepts r b {} (workloads ys ++ tasks) := by
  have eq : workloads xs = workloads ys := by
    simpa [workloads, Function.comp_def] using congrArg (List.map Request.receiver) windows
  rw [eq]

theorem registration_examples :
    accepts 2 10 {} [.receiver 2, .ordinary 4, .receiver 2] = true ∧
    accepts 2 10 {} [.ordinary 5, .receiver 2, .receiver 2] = false ∧
    accepts 1 10 {} [.receiver 2, .receiver 2] = false ∧
    accepts 2 10 {} [.receiver 0, .receiver 0, .receiver 0] = false := by decide
end Scheduler
