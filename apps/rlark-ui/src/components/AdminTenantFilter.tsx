import { useEffect, useId, useRef, useState, type KeyboardEvent } from "react";
import { Building2, Check, ChevronDown, Search } from "lucide-react";
import "../styles/admin/tenant-filter.css";

type TenantOption = { id: string; displayName?: string; name?: string };

export function AdminTenantFilter({
  tenants,
  value,
  onChange,
  zh,
  allTenants = false,
  label,
  inForm = false,
}: {
  tenants: TenantOption[];
  value: string;
  onChange: (id: string) => void;
  zh: boolean;
  allTenants?: boolean;
  label?: string;
  inForm?: boolean;
}) {
  const root = useRef<HTMLDivElement>(null);
  const trigger = useRef<HTMLButtonElement>(null);
  const search = useRef<HTMLInputElement>(null);
  const panelID = useId();
  const [open, setOpen] = useState(false);
  const [query, setQuery] = useState("");
  const fieldLabel = label ?? (zh ? "租户" : "Tenant");
  const empty = allTenants
    ? zh
      ? "所有租户（只读）"
      : "All tenants (read-only)"
    : zh
      ? "请选择租户"
      : "Select a tenant";
  const name = (t: TenantOption) => t.displayName || t.name || t.id;
  const current = tenants.find((t) => t.id === value);
  const term = query.trim().toLowerCase();
  const matches = tenants.filter((t) =>
    `${name(t)} ${t.id}`.toLowerCase().includes(term),
  );
  const showEmpty = !inForm && !term && (allTenants || Boolean(value));

  useEffect(() => {
    if (!open) return;
    search.current?.focus();
    const dismiss = (event: PointerEvent) => {
      if (!root.current?.contains(event.target as Node)) setOpen(false);
    };
    document.addEventListener("pointerdown", dismiss);
    return () => document.removeEventListener("pointerdown", dismiss);
  }, [open]);

  function close() {
    setOpen(false);
    trigger.current?.focus();
  }
  function choose(id: string) {
    close();
    if (id !== value) onChange(id);
  }
  function onKeyDown(event: KeyboardEvent) {
    if (event.key === "Escape") {
      event.preventDefault();
      event.stopPropagation();
      close();
      return;
    }
    if (event.key !== "ArrowDown" && event.key !== "ArrowUp") return;
    const options = Array.from(
      root.current?.querySelectorAll<HTMLButtonElement>(
        ".admin-tenant-option",
      ) || [],
    );
    if (!options.length) return;
    event.preventDefault();
    const index = options.indexOf(document.activeElement as HTMLButtonElement);
    const next =
      event.key === "ArrowDown"
        ? (index + 1) % options.length
        : index <= 0
          ? options.length - 1
          : index - 1;
    options[next].focus();
  }
  return (
    <div
      className={inForm ? "admin-tenant-filter in-form" : "admin-tenant-filter"}
      ref={root}
      onBlur={(e) => {
        if (e.relatedTarget && !e.currentTarget.contains(e.relatedTarget))
          setOpen(false);
      }}
    >
      {inForm && <label htmlFor={panelID + "-trigger"}>{fieldLabel}</label>}
      <button
        id={panelID + "-trigger"}
        type="button"
        className="admin-tenant-trigger"
        aria-haspopup="dialog"
        aria-expanded={open}
        aria-controls={open ? panelID : undefined}
        ref={trigger}
        onClick={() => {
          setQuery("");
          setOpen(!open);
        }}
      >
        <Building2 size={17} aria-hidden="true" />
        {!inForm && <span>{fieldLabel}</span>}
        <strong>{current ? name(current) : value || empty}</strong>
        <ChevronDown size={15} aria-hidden="true" />
      </button>
      {open && (
        <div
          id={panelID}
          role="dialog"
          aria-label={fieldLabel}
          className="admin-tenant-popover"
          onKeyDown={onKeyDown}
        >
          <label className="admin-tenant-search">
            <Search size={15} aria-hidden="true" />
            <input
              type="search"
              ref={search}
              value={query}
              onChange={(e) => setQuery(e.target.value)}
              onKeyDown={(event) => {
                if (event.key === "Enter") {
                  event.preventDefault();
                  const first = matches[0];
                  if (first && (term || !showEmpty)) choose(first.id);
                }
              }}
              aria-label={zh ? "搜索租户名称或 ID" : "Search tenant name or ID"}
              placeholder={
                zh ? "搜索租户名称或 ID" : "Search tenant name or ID"
              }
            />
          </label>
          <div className="admin-tenant-options">
            {showEmpty && (
              <button
                type="button"
                className="admin-tenant-option"
                aria-pressed={!value}
                onClick={() => choose("")}
              >
                <strong>
                  {allTenants ? empty : zh ? "清除选择" : "Clear selection"}
                </strong>
                {!value && <Check size={15} />}
              </button>
            )}
            {matches.map((t) => (
              <button
                type="button"
                key={t.id}
                className="admin-tenant-option"
                aria-pressed={value === t.id}
                onClick={() => choose(t.id)}
              >
                <span>
                  <strong>{name(t)}</strong>
                  {name(t) !== t.id && <small>{t.id}</small>}
                </span>
                {value === t.id && <Check size={15} />}
              </button>
            ))}
            {!matches.length && !showEmpty && (
              <p role="status">
                {zh ? "没有匹配的租户" : "No matching tenants"}
              </p>
            )}
          </div>
        </div>
      )}
    </div>
  );
}
