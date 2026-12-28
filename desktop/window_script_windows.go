package main

import "encoding/json"

const evaluateMethod = "Runtime.evaluate"

type evaluation struct {
	Expression    string `json:"expression"`
	UserGesture   bool   `json:"userGesture"`
	ReturnByValue bool   `json:"returnByValue"`
}

func evaluated(script string) (string, error) {
	call, err := json.Marshal(evaluation{Expression: script, ReturnByValue: true})
	return string(call), err
}

func answeredYes(reply string) bool {
	var said struct {
		Result struct {
			Type  string `json:"type"`
			Value bool   `json:"value"`
		} `json:"result"`
	}
	return json.Unmarshal([]byte(reply), &said) == nil && said.Result.Type == "boolean" && said.Result.Value
}
