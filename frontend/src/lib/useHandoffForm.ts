import { useEffect, useState } from "react";
import { useLocation, useNavigate } from "react-router-dom";

/** An intentional in-app shortcut opens the form once. URLs never select a person. */
export function useHandoffForm(action: "person" | "witness") {
  const location = useLocation();
  const navigate = useNavigate();
  const [open, setOpen] = useState(() => location.state?.handoffAction === action);
  useEffect(() => {
    if (location.state?.handoffAction !== action) return;
    const rest = { ...location.state };
    delete rest.handoffAction;
    navigate({ pathname: location.pathname, search: location.search, hash: location.hash }, {
      replace: true, state: Object.keys(rest).length ? rest : null,
    });
  }, [action, location, navigate]);
  return [open, setOpen] as const;
}
