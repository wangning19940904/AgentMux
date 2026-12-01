import { Send } from "lucide-react";
import { useState } from "react";
import { api } from "../api";
import type { SuperAgentQuestionAsk } from "../api";
import { useI18n } from "../i18n";
import type { CardContext } from "./superAgentCards";

// A post with questions the agent sent people, waiting for answers. Each
// option is a button that answers its question at once; words of one's own
// go in the box under the question.
export function QuestionCard({ ask, context }: { ask: SuperAgentQuestionAsk; context: CardContext }) {
  const { t } = useI18n();
  const { agentID, busy, run, time } = context;
  const [words, setWords] = useState<Record<number, string>>({});
  const answer = (index: number, choice?: number) => run("answer-question", async () => {
    await api.answerSuperAgentQuestions(agentID, ask.id, [choice ? { index, choice } : { index, text: words[index] ?? "" }]);
    setWords({ ...words, [index]: "" });
  });
  return (
    <article className="super-agent-plan super-agent-question">
      <header>
        <strong>{ask.questions[0]?.question}</strong>
        <span className="status-badge status-queued">{t("superAgents.questions.waiting")}</span>
      </header>
      <small>{t("superAgents.questions.where", { place: ask.place, thread: ask.on_behalf_of })}</small>
      {ask.text && <p>{ask.text}</p>}
      <ol>
        {ask.questions.map((question, index) => (
          <li key={index}>
            <strong>{question.question}</strong>
            {question.answer ? (
              <div className="muted">{t("superAgents.questions.answered", { answer: question.answer, name: question.answered_by ?? "" })}</div>
            ) : (
              <div className="control-row">
                {(question.options ?? []).map((option, number) => (
                  <button key={option} className="ghost-action" disabled={Boolean(busy)} onClick={() => answer(index, number + 1)}>{option}</button>
                ))}
                <input aria-label={t("superAgents.questions.ownWords")} placeholder={t("superAgents.questions.ownWords")} value={words[index] ?? ""}
                  onChange={(event) => setWords({ ...words, [index]: event.target.value })} />
                <button className="action" disabled={Boolean(busy) || !(words[index] ?? "").trim()} onClick={() => answer(index)}><Send size={13} /> {t("superAgents.questions.send")}</button>
              </div>
            )}
          </li>
        ))}
      </ol>
      <time>{time(ask.asked_at)}</time>
    </article>
  );
}
