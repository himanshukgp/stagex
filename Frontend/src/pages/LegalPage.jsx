import { useEffect } from "react";
import { Link } from "react-router-dom";
import { legalDocs, legalLinks } from "../content/legal";

// Phrases in the policy text that should jump to the matching page or contact.
const LINK_PHRASES = [
  ["Cancellation & Refund Policy", "/cancellation-and-refund-policy"],
  ["Cancellation and Refund Policy", "/cancellation-and-refund-policy"],
  ["Terms & Conditions", "/terms-and-conditions"],
  ["Privacy Policy", "/privacy-policy"],
  ["info@iigstagex.ai", "mailto:info@iigstagex.ai"],
  ["+91 9090030088", "tel:+919090030088"],
  ["https://iigstagex.ai", "https://iigstagex.ai"],
];

function linkify(text, keyPrefix) {
  const nodes = [];
  let rest = text;
  let n = 0;
  while (rest.length) {
    let best = null;
    for (const [phrase, to] of LINK_PHRASES) {
      const at = rest.indexOf(phrase);
      if (at >= 0 && (best == null || at < best.at)) best = { at, phrase, to };
    }
    if (!best) {
      nodes.push(rest);
      break;
    }
    if (best.at > 0) nodes.push(rest.slice(0, best.at));
    const external = best.to.startsWith("http") || best.to.startsWith("mailto") || best.to.startsWith("tel");
    nodes.push(
      external ? (
        <a key={`${keyPrefix}-${n}`} href={best.to}>
          {best.phrase}
        </a>
      ) : (
        <Link key={`${keyPrefix}-${n}`} to={best.to}>
          {best.phrase}
        </Link>
      )
    );
    n += 1;
    rest = rest.slice(best.at + best.phrase.length);
  }
  return nodes;
}

// LegalPage renders one published policy. `doc` is a key of legalDocs.
export default function LegalPage({ doc }) {
  const policy = legalDocs[doc];

  useEffect(() => {
    document.title = `${policy.title} — IIG StageX`;
    window.scrollTo(0, 0);
  }, [policy.title]);

  return (
    <article className="legal">
      <p className="tag">IIG StageX</p>
      <h1>{policy.title}</h1>
      <p className="legal-kicker">An initiative of IIG Arts Academy</p>
      <nav className="legal-jump" aria-label="Policies">
        {legalLinks.map((item) => (
          <Link key={item.to} to={item.to} className={item.doc === doc ? "on" : ""}>
            {item.label}
          </Link>
        ))}
      </nav>
      {policy.sections.map((section) => (
        <section key={section.heading}>
          <h2>{section.heading}</h2>
          {section.blocks.map((block, i) => {
            if (typeof block === "string") {
              const sub = /^\d+\.\d+\s/.test(block);
              return sub ? (
                <h3 key={i}>{block}</h3>
              ) : (
                <p key={i}>{linkify(block, `${section.heading}-${i}`)}</p>
              );
            }
            return (
              <ul key={i}>
                {block.list.map((item) => (
                  <li key={item}>{linkify(item, `${section.heading}-${i}-${item.slice(0, 12)}`)}</li>
                ))}
              </ul>
            );
          })}
        </section>
      ))}
    </article>
  );
}
