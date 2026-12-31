@apps @authenticated @core
Feature: Switch app mode
  Scenario: Switch a Chatbot app to Chatflow
    Given I am signed in as the default E2E admin
    And a Chatbot with a simple prompt has been created via API
    When I open the apps console
    And I open the options menu for the last created E2E app
    And I click "Switch to Workflow Orchestrate" in the app options menu
    And I confirm the app switch
    Then I should land on the new Chatflow editor
