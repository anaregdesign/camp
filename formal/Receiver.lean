import Scheduler

def main : IO Unit := do
  for b in List.range 5 do
    for r in List.range 5 do
      for t in List.range 5 do
        IO.println s!"{b+1} {r+1} {t+1} {Scheduler.coexist (b+1) (r+1) (t+1)}"
