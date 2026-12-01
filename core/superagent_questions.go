package core

import "time"

// SuperAgentTriggerAskAnswer tells the brain that people answered the
// questions it asked elsewhere on behalf of a thread, by pressing an option
// on a card or in the Console. It comes from AgentMux, on the thread that
// waits for the answers.
const SuperAgentTriggerAskAnswer = "ask_answer"

// SuperAgentQuestion is one question the brain put to people with a post,
// with up to eight options to choose from. A person may always answer in
// their own words instead. Answer is the chosen option's text or those words;
// Choice is the chosen option's number, from 1, and 0 for words of their own
// or no answer yet.
type SuperAgentQuestion struct {
	Question   string    `json:"question"`
	Options    []string  `json:"options,omitempty"`
	Answer     string    `json:"answer,omitempty"`
	Choice     int       `json:"choice,omitempty"`
	AnsweredBy string    `json:"answered_by,omitempty"`
	AnsweredAt time.Time `json:"answered_at,omitzero"`
}

// SuperAgentQuestionAsk is a post with questions that waits for answers, as
// the Console lists it.
type SuperAgentQuestionAsk struct {
	ID string `json:"id"`
	// Place is where the questions were posted, and OnBehalfOf the thread
	// that waits for the answers.
	Place      string               `json:"place"`
	OnBehalfOf string               `json:"on_behalf_of"`
	Text       string               `json:"text"`
	Questions  []SuperAgentQuestion `json:"questions"`
	AskedAt    time.Time            `json:"asked_at"`
}
