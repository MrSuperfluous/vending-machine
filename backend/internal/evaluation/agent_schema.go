package evaluation

import (
	"bytes"
	"encoding/json"
	"errors"
	"sort"
	"strconv"
)

const maxStructuredResponseBytes = 24000

func schemaFor(role string) OutputSchema {
	stringField, boolField, intField := outputShape{Type: "string"}, outputShape{Type: "boolean"}, outputShape{Type: "integer"}
	if role == AgentFeedback {
		lesson := objectShape(map[string]outputShape{"sku_id": stringField, "text": stringField})
		return OutputSchema{Name: "commercial_feedback", Shape: objectShape(map[string]outputShape{
			"lessons": {Type: "array", Items: &lesson},
		})}
	}
	item := map[string]outputShape{
		"sku_id": stringField, "rationale": stringField, "estimated_profit_impact_minor": intField,
	}
	switch role {
	case AgentMargin:
		item["change_price"], item["selling_price_minor"] = boolField, intField
	case AgentPromotion:
		item["change_promotion"], item["discount_bps"], item["promotion_minutes"] = boolField, intField, intField
	case AgentProcurement:
		item["qty"] = intField
	}
	itemShape := objectShape(item)
	root := objectShape(map[string]outputShape{
		"summary": stringField, "skus": {Type: "array", Items: &itemShape},
	})
	return OutputSchema{Name: "commercial_" + role, Shape: root}
}

func objectShape(fields map[string]outputShape) outputShape {
	names := make([]string, 0, len(fields))
	for name := range fields {
		names = append(names, name)
	}
	sort.Strings(names)
	allowExtra := false
	return outputShape{Type: "object", Properties: fields, Required: names, AdditionalProperties: &allowExtra}
}

func decodeStructured(response LanguageResponse, schema OutputSchema, target any) error {
	if len(response.ToolCalls) > 0 || len(response.Text) > maxStructuredResponseBytes ||
		!validShape(schema.Shape, []byte(response.Text)) {
		return errors.New("commercial LLM returned an invalid structured response")
	}
	if err := json.Unmarshal([]byte(response.Text), target); err != nil {
		return errors.New("commercial LLM structured response could not be decoded")
	}
	return nil
}

func validShape(shape outputShape, content []byte) bool {
	content = bytes.TrimSpace(content)
	if len(content) == 0 || bytes.Equal(content, []byte("null")) {
		return false
	}
	switch shape.Type {
	case "object":
		var object map[string]json.RawMessage
		if json.Unmarshal(content, &object) != nil || len(object) != len(shape.Required) {
			return false
		}
		for _, key := range shape.Required {
			if !validShape(shape.Properties[key], object[key]) {
				return false
			}
		}
		return true
	case "array":
		var array []json.RawMessage
		if json.Unmarshal(content, &array) != nil || len(array) > 10 {
			return false
		}
		for _, item := range array {
			if !validShape(*shape.Items, item) {
				return false
			}
		}
		return true
	case "string":
		var value string
		return json.Unmarshal(content, &value) == nil && len(value) <= 1500
	case "integer":
		_, err := strconv.ParseInt(string(content), 10, 64)
		return err == nil
	case "boolean":
		return bytes.Equal(content, []byte("true")) || bytes.Equal(content, []byte("false"))
	}
	return false
}
